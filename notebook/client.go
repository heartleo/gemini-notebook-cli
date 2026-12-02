package notebook

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

const maxResponseBytes = 16 * 1024 * 1024

type requestAuth uint8

const (
	userCredentials requestAuth = iota + 1
	authorizedUploadURL
)

// Options injects transport and credentials without mutable global state.
type Options struct {
	Endpoint    string
	Project     string
	TokenSource oauth2.TokenSource
	HTTPClient  *http.Client
	MaxRetries  int
	DryRun      func(Plan) error
}

// Client is reusable. The supplied token source must support concurrent use if
// callers share the client across goroutines (oauth2.ReuseTokenSource does).
type Client struct {
	endpoint *url.URL
	project  string
	tokens   oauth2.TokenSource
	http     *http.Client
	retries  int
	plan     func(Plan) error
}

// NewClient returns a client for the API. Endpoint defaults to DefaultEndpoint
// and must be an HTTPS origin, or HTTP for a loopback test server. MaxRetries,
// from 0 to 10, applies only to GET requests that fail with a transient status.
// The client does not follow redirects, so credentials are never sent to a
// redirect target.
func NewClient(options Options) (*Client, error) {
	endpoint := options.Endpoint
	if endpoint == "" {
		endpoint = DefaultEndpoint
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, &ValidationError{Message: "invalid API endpoint"}
	}
	if err := validateEndpoint(u); err != nil {
		return nil, err
	}
	if options.MaxRetries < 0 || options.MaxRetries > 10 {
		return nil, &ValidationError{Message: "max retries must be between 0 and 10"}
	}
	hc := &http.Client{Timeout: 60 * time.Second}
	if options.HTTPClient != nil {
		clientCopy := *options.HTTPClient
		hc = &clientCopy
	}
	// Do not follow redirects while carrying authorization or upload credentials.
	hc.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{endpoint: u, project: options.Project, tokens: options.TokenSource, http: hc, retries: options.MaxRetries, plan: options.DryRun}, nil
}

func validateEndpoint(u *url.URL) error {
	loopback := u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback()
	if u.Host == "" || (u.Scheme != "https" && !(u.Scheme == "http" && loopback)) ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return &ValidationError{Message: "endpoint must be an HTTPS origin (HTTP is allowed only for a loopback test server)"}
	}
	return nil
}

func (c *Client) requestURL(path string, query url.Values) string {
	u := *c.endpoint
	u.Path = path
	u.RawQuery = query.Encode()
	return u.String()
}

func (c *Client) doJSON(ctx context.Context, method, path string, query url.Values, body any, output any) error {
	var encoded []byte
	if body != nil {
		var err error
		encoded, err = json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encode request: %w", err)
		}
	}
	if c.plan != nil {
		return c.plan(Plan{Method: method, URL: c.requestURL(path, query), Body: encoded, Project: c.project})
	}
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, method, c.requestURL(path, query), bytes.NewReader(encoded))
		if err != nil {
			return fmt.Errorf("create request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := c.send(req, userCredentials)
		if err != nil {
			return err
		}
		err = decodeResponse(resp, output)
		if err == nil {
			return nil
		}
		apiErr, ok := errors.AsType[*APIError](err)
		if method != http.MethodGet || !ok || attempt >= c.retries || !retryable(apiErr.HTTPStatus) {
			return err
		}
		delay := retryDelay(resp.Header, apiErr, attempt)
		// Return the original service error rather than ignoring a long server
		// cooldown or leaving a one-shot CLI asleep for an unbounded period.
		if delay > 30*time.Second {
			return err
		}
		if err := sleep(ctx, delay); err != nil {
			return err
		}
	}
}

func (c *Client) send(req *http.Request, authentication requestAuth) (*http.Response, error) {
	req.Header.Set("User-Agent", "gemini-notebook-cli")
	if authentication != userCredentials && authentication != authorizedUploadURL {
		return nil, errors.New("invalid request authentication mode")
	}
	if authentication == userCredentials {
		if c.tokens == nil {
			return nil, &CredentialsError{Message: "Notebook credentials are required"}
		}
		token, err := c.tokens.Token()
		if err != nil {
			if req.Context().Err() != nil {
				return nil, req.Context().Err()
			}
			return nil, &CredentialsError{Message: "refresh Notebook credentials: run auth login again or check ADC scopes"}
		}
		if token.AccessToken == "" {
			return nil, &CredentialsError{Message: "credential provider returned an empty access token"}
		}
		req.Header.Set("Authorization", "Bearer "+token.AccessToken)
		if c.project != "" {
			req.Header.Set("x-goog-user-project", c.project)
		}
	}
	resp, err := c.http.Do(req)
	if err != nil {
		// url.Error may contain an authorized upload URL. Unwrap to avoid printing it.
		if urlErr, ok := errors.AsType[*url.Error](err); ok {
			err = urlErr.Err
		}
		return nil, fmt.Errorf("send HTTP request: %w", err)
	}
	return resp, nil
}

func decodeResponse(resp *http.Response, output any) error {
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return fmt.Errorf("read API response: %w", err)
	}
	if len(data) > maxResponseBytes {
		return errors.New("API response exceeds 16 MiB")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var envelope struct {
			Error Status `json:"error"`
		}
		_ = json.Unmarshal(data, &envelope)
		if envelope.Error.Message == "" {
			envelope.Error.Message = http.StatusText(resp.StatusCode)
		}
		return &APIError{HTTPStatus: resp.StatusCode, Status: envelope.Error}
	}
	if output == nil {
		return nil
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return errors.New("API returned an empty JSON response")
	}
	if err := json.Unmarshal(data, output); err != nil {
		return fmt.Errorf("decode API response: %w", err)
	}
	switch value := output.(type) {
	case *Notebook:
		if value.Name == "" {
			return errors.New("API response did not contain a notebook resource name")
		}
	case *Source:
		if value.Name == "" {
			return errors.New("API response did not contain a source resource name")
		}
	}
	return nil
}

func retryable(status int) bool {
	return status == 429 || status == 500 || status == 502 || status == 503 || status == 504
}

func retryDelay(headers http.Header, apiErr *APIError, attempt int) time.Duration {
	delay := time.Duration(1<<min(attempt, 5)) * time.Second
	delay = delay/2 + time.Duration(rand.Int64N(int64(delay/2)+1))
	if seconds, err := strconv.Atoi(headers.Get("Retry-After")); err == nil && seconds > 0 {
		delay = max(delay, time.Duration(seconds)*time.Second)
	} else if when, err := http.ParseTime(headers.Get("Retry-After")); err == nil {
		delay = max(delay, time.Until(when))
	}
	for _, raw := range apiErr.Status.Details {
		var detail struct {
			Type       string `json:"@type"`
			RetryDelay string `json:"retryDelay"`
		}
		if json.Unmarshal(raw, &detail) == nil && strings.HasSuffix(detail.Type, "google.rpc.RetryInfo") {
			if parsed, err := time.ParseDuration(detail.RetryDelay); err == nil {
				delay = max(delay, parsed)
			}
		}
	}
	return delay
}

func sleep(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
