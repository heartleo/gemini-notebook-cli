package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/oauth2"

	"github.com/heartleo/gemini-notebook-cli/notebook"
)

// TokenInfo contains safe identity/permission diagnostics, never the token itself.
type TokenInfo struct {
	Email            string   `json:"email,omitempty"`
	Audience         string   `json:"audience,omitempty"`
	Scopes           []string `json:"scopes"`
	ExpiresInSeconds int      `json:"expiresInSeconds"`
	NotebookRead     bool     `json:"notebookRead"`
	NotebookWrite    bool     `json:"notebookWrite"`
}

// Inspect verifies a token against Google's diagnostic service. It does not prove
// that a quota project has enabled the Notebook API; callers check that separately.
func Inspect(ctx context.Context, source oauth2.TokenSource, httpClient *http.Client) (TokenInfo, error) {
	token, err := source.Token()
	if err != nil {
		if ctx.Err() != nil {
			return TokenInfo{}, ctx.Err()
		}
		return TokenInfo{}, &Error{Message: "could not refresh the selected credentials"}
	}
	u := "https://oauth2.googleapis.com/tokeninfo?" + url.Values{"access_token": {token.AccessToken}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return TokenInfo{}, errors.New("create token inspection request")
	}
	client := *httpClient
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return TokenInfo{}, ctx.Err()
		}
		return TokenInfo{}, errors.New("token inspection request failed")
	}
	defer response.Body.Close()
	if response.StatusCode == 400 || response.StatusCode == 401 {
		return TokenInfo{}, &Error{Message: "Google rejected the access token; sign in again"}
	}
	if response.StatusCode != 200 {
		return TokenInfo{}, fmt.Errorf("token inspection returned HTTP %d", response.StatusCode)
	}
	var result struct {
		Email    string          `json:"email"`
		Audience string          `json:"aud"`
		Scope    string          `json:"scope"`
		Expires  json.RawMessage `json:"expires_in"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1024*1024)).Decode(&result); err != nil {
		return TokenInfo{}, errors.New("invalid token inspection response")
	}
	seconds, _ := strconv.Atoi(strings.Trim(string(result.Expires), "\""))
	info := TokenInfo{Email: result.Email, Audience: result.Audience, Scopes: strings.Fields(result.Scope), ExpiresInSeconds: seconds}
	for _, scope := range info.Scopes {
		if scope == notebook.Scope {
			info.NotebookRead = true
			info.NotebookWrite = true
		}
		if scope == notebook.ReadonlyScope {
			info.NotebookRead = true
		}
	}
	return info, nil
}
