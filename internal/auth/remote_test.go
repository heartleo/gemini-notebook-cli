package auth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"

	"github.com/heartleo/gemini-notebook-cli/internal/redact"
	"github.com/heartleo/gemini-notebook-cli/notebook"
)

const testRedirect = "http://127.0.0.1:45678/oauth/callback"

func TestParseRedirectRejectsUnsafeInput(t *testing.T) {
	t.Parallel()
	const state = "expected-state"
	for name, raw := range map[string]string{
		"wrong state":      testRedirect + "?code=leaky-code-value&state=other",
		"missing state":    testRedirect + "?code=leaky-code-value",
		"wrong port":       "http://127.0.0.1:1/oauth/callback?code=leaky-code-value&state=" + state,
		"wrong host":       "http://evil.example:45678/oauth/callback?code=leaky-code-value&state=" + state,
		"localhost alias":  "http://localhost:45678/oauth/callback?code=leaky-code-value&state=" + state,
		"wrong path":       "http://127.0.0.1:45678/other?code=leaky-code-value&state=" + state,
		"https scheme":     "https://127.0.0.1:45678/oauth/callback?code=leaky-code-value&state=" + state,
		"userinfo":         "http://user@127.0.0.1:45678/oauth/callback?code=leaky-code-value&state=" + state,
		"error parameter":  testRedirect + "?error=access_denied&state=" + state,
		"missing code":     testRedirect + "?state=" + state,
		"bare code":        "leaky-code-value",
		"unparseable text": "%zz",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			code, err := parseRedirect(raw, testRedirect, state)
			if code != "" || err == nil {
				t.Fatalf("accepted %q: code=%q err=%v", raw, code, err)
			}
			if _, ok := errors.AsType[*Error](err); !ok {
				t.Fatalf("not an authentication error: %v", err)
			}
			if strings.Contains(err.Error(), "leaky-code-value") {
				t.Fatalf("error leaks the authorization code: %v", err)
			}
		})
	}
	if _, err := parseRedirect(testRedirect+"?error=access_denied&state="+state, testRedirect, state); err == nil || !strings.Contains(err.Error(), "access_denied") {
		t.Fatalf("denial reason not reported: %v", err)
	}
}

func TestParseRedirectAcceptsExactLoopbackURL(t *testing.T) {
	t.Parallel()
	code, err := parseRedirect(" "+testRedirect+"?code=good-code-value&state=s&scope=x \n", testRedirect, "s")
	if err != nil || code != "good-code-value" {
		t.Fatalf("code=%q err=%v", code, err)
	}
}

// authorizationRequest extracts the redirect URI, state, and PKCE challenge from
// the first line of login output that carries the authorization URL.
func authorizationRequest(t *testing.T, data []byte) (url.Values, bool) {
	t.Helper()
	if !strings.Contains(string(data), "Open this URL") {
		return nil, false
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	parsed, err := url.Parse(lines[len(lines)-1])
	if err != nil {
		t.Error(err)
		return nil, false
	}
	return parsed.Query(), true
}

func TestPastedRedirectCompletesLogin(t *testing.T) {
	redact.Reset()
	t.Cleanup(redact.Reset)
	forms := make(chan url.Values, 1)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		forms <- r.PostForm
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"issued-access-token","refresh_token":"issued-refresh-token","token_type":"Bearer","expires_in":3600}`)
	}))
	defer provider.Close()
	config := &oauth2.Config{ClientID: "id", ClientSecret: "client-secret-value", Scopes: []string{notebook.Scope},
		Endpoint: oauth2.Endpoint{AuthURL: "https://example.org/auth", TokenURL: provider.URL, AuthStyle: oauth2.AuthStyleInParams}}
	reader, writer := io.Pipe()
	defer writer.Close()
	var challenge, redirect string
	output := writeFunc(func(data []byte) (int, error) {
		if query, ok := authorizationRequest(t, data); ok {
			challenge, redirect = query.Get("code_challenge"), query.Get("redirect_uri")
			pasted := redirect + "?state=" + url.QueryEscape(query.Get("state")) + "&code=pasted-auth-code\n"
			go func() { _, _ = io.WriteString(writer, pasted) }()
		}
		return len(data), nil
	})
	store := &memoryStore{}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := loginLoopback(ctx, config, LoginOptions{NoBrowser: true, Input: reader, Output: output, Store: store, Project: "project"}); err != nil {
		t.Fatal(err)
	}
	form := <-forms
	digest := sha256.Sum256([]byte(form.Get("code_verifier")))
	if base64.RawURLEncoding.EncodeToString(digest[:]) != challenge || form.Get("code") != "pasted-auth-code" || form.Get("redirect_uri") != redirect {
		t.Fatalf("exchange lost PKCE, code, or redirect: %v", form)
	}
	if store.saved == nil || store.saved.Token.RefreshToken != "issued-refresh-token" || store.saved.Project != "project" {
		t.Fatal("pasted login did not persist credentials")
	}
	for _, secret := range []string{"pasted-auth-code", "issued-access-token", "issued-refresh-token"} {
		if got := redact.Scrub("x " + secret + " y"); strings.Contains(got, secret) {
			t.Fatalf("%q was not registered for redaction", secret)
		}
	}
}

func TestPastedRedirectWithWrongStateIsRejectedBeforeExchange(t *testing.T) {
	t.Parallel()
	var exchanges atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { exchanges.Add(1) }))
	defer provider.Close()
	config := &oauth2.Config{ClientID: "id", Endpoint: oauth2.Endpoint{AuthURL: "https://example.org/auth", TokenURL: provider.URL}}
	reader, writer := io.Pipe()
	defer writer.Close()
	output := writeFunc(func(data []byte) (int, error) {
		if query, ok := authorizationRequest(t, data); ok {
			go func() { _, _ = io.WriteString(writer, query.Get("redirect_uri")+"?state=forged&code=stolen-code\n") }()
		}
		return len(data), nil
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	err := loginLoopback(ctx, config, LoginOptions{NoBrowser: true, Input: reader, Output: output, Store: &memoryStore{}})
	if _, ok := errors.AsType[*Error](err); !ok || strings.Contains(err.Error(), "stolen-code") {
		t.Fatalf("err=%v", err)
	}
	if exchanges.Load() != 0 {
		t.Fatal("a forged redirect reached the token endpoint")
	}
}

func TestPasteInputCancellation(t *testing.T) {
	t.Parallel()
	reader, writer := io.Pipe()
	defer writer.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	config := &oauth2.Config{ClientID: "id", Endpoint: oauth2.Endpoint{AuthURL: "https://example.org/auth"}}
	err := loginLoopback(ctx, config, LoginOptions{NoBrowser: true, Input: reader, Output: io.Discard, Store: &memoryStore{}})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err=%v", err)
	}
}

func TestCancellationDuringCodeExchangeRemainsMatchable(t *testing.T) {
	t.Parallel()
	provider := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(time.Second):
		}
	}))
	defer provider.Close()
	config := &oauth2.Config{ClientID: "id", Endpoint: oauth2.Endpoint{AuthURL: "https://example.org/auth", TokenURL: provider.URL, AuthStyle: oauth2.AuthStyleInParams}}
	reader, writer := io.Pipe()
	defer writer.Close()
	output := writeFunc(func(data []byte) (int, error) {
		if query, ok := authorizationRequest(t, data); ok {
			go func() {
				_, _ = io.WriteString(writer, query.Get("redirect_uri")+"?state="+url.QueryEscape(query.Get("state"))+"&code=slow\n")
			}()
		}
		return len(data), nil
	})
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	err := loginLoopback(ctx, config, LoginOptions{NoBrowser: true, Input: reader, Output: output, Store: &memoryStore{}})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cancellation was converted to auth failure: %v", err)
	}
}

func clientJSON(t *testing.T, authURI, tokenURI string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "client.json")
	data, err := json.Marshal(map[string]any{"installed": map[string]any{"client_id": "custom.apps.googleusercontent.com", "client_secret": "fixture",
		"auth_uri": authURI, "token_uri": tokenURI, "redirect_uris": []string{"http://localhost"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// The release-client tests mutate package state, so they are not parallel.
func TestLoginWithoutAnyClientIsAUsageError(t *testing.T) {
	previous := releaseClientID
	releaseClientID = ""
	t.Cleanup(func() { releaseClientID = previous })
	err := Login(t.Context(), LoginOptions{NoBrowser: true, Store: &memoryStore{}, Output: io.Discard})
	validation, ok := errors.AsType[*notebook.ValidationError](err)
	if !ok || !strings.Contains(validation.Message, "--client-secret") || !strings.Contains(validation.Message, ClientSecretFileEnv) {
		t.Fatalf("err=%v", err)
	}
	// A new user also needs to know where a client comes from and how to remember it.
	for _, want := range []string{"console.cloud.google.com/auth/clients", "Desktop app", "config set client-secret-file", "--auth adc", "GEMINI_NOTEBOOK_ACCESS_TOKEN"} {
		if !strings.Contains(validation.Message, want) {
			t.Errorf("message does not mention %q: %s", want, validation.Message)
		}
	}
	if strings.Contains(validation.Message, "\n") {
		t.Error("the message must stay on one line so JSON-mode stderr keeps one object per line")
	}
	if ReleaseClientConfigured() {
		t.Fatal("source builds must not embed an OAuth client")
	}
}

func TestEmbeddedReleaseClientIsUsedOnlyWithoutAFile(t *testing.T) {
	previousID, previousSecret := releaseClientID, releaseClientSecret
	releaseClientID, releaseClientSecret = "release.apps.googleusercontent.com", "release-secret"
	t.Cleanup(func() { releaseClientID, releaseClientSecret = previousID, previousSecret })
	config, source, err := loadClient("", []string{notebook.Scope})
	if err != nil || source != ClientFromReleaseB || config.ClientID != "release.apps.googleusercontent.com" || config.Endpoint != google.Endpoint {
		t.Fatalf("config=%+v source=%s err=%v", config, source, err)
	}
	config, source, err = loadClient(clientJSON(t, google.Endpoint.AuthURL, google.Endpoint.TokenURL), []string{notebook.Scope})
	if err != nil || source != ClientFromFile || config.ClientID != "custom.apps.googleusercontent.com" {
		t.Fatalf("explicit file did not override the embedded client: %+v %s %v", config, source, err)
	}
}

// unavailableStore is a credential store whose probe fails, such as a host with
// no keyring backend.
type unavailableStore struct{ memoryStore }

func (*unavailableStore) Probe() error {
	return &Error{Message: "OS credential store unavailable; fixture"}
}

func TestLoginFailsBeforeAuthorizationWhenTheStoreIsUnavailable(t *testing.T) {
	t.Parallel()
	var output strings.Builder
	store := &unavailableStore{}
	err := Login(t.Context(), LoginOptions{ClientSecretPath: clientJSON(t, google.Endpoint.AuthURL, google.Endpoint.TokenURL), NoBrowser: true, Store: store, Output: &output})
	if _, ok := errors.AsType[*Error](err); !ok {
		t.Fatalf("err=%v", err)
	}
	if output.Len() != 0 {
		t.Fatalf("an authorization URL was printed although the login could not be saved: %q", output.String())
	}
}

func TestLoginExplainsWebApplicationClients(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "web.json")
	data, err := json.Marshal(map[string]any{"web": map[string]any{"client_id": "web.apps.googleusercontent.com", "client_secret": "web-secret-fixture",
		"auth_uri": google.Endpoint.AuthURL, "token_uri": google.Endpoint.TokenURL, "redirect_uris": []string{"https://example.org/callback"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err = loadClient(path, []string{notebook.Scope})
	authError, ok := errors.AsType[*Error](err)
	if !ok || !strings.Contains(authError.Message, "Desktop app") || strings.Contains(authError.Message, "web-secret-fixture") {
		t.Fatalf("web client file was not explained: %v", err)
	}
}

func TestLoginRejectsNonGoogleEndpointsAndBadFiles(t *testing.T) {
	t.Parallel()
	err := Login(t.Context(), LoginOptions{ClientSecretPath: clientJSON(t, "https://evil.example/auth", "https://evil.example/token"), NoBrowser: true, Store: &memoryStore{}, Output: io.Discard})
	if _, ok := errors.AsType[*Error](err); !ok {
		t.Fatalf("custom endpoints accepted: %v", err)
	}
	bad := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(bad, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := errors.AsType[*Error](Login(t.Context(), LoginOptions{ClientSecretPath: bad, Store: &memoryStore{}, Output: io.Discard})); !ok {
		t.Fatal("malformed client file accepted")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestTokenInspectionDoesNotExposeToken(t *testing.T) {
	t.Parallel()
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "oauth2.googleapis.com" || r.URL.Query().Get("access_token") != "private-token" {
			t.Error("invalid inspection request")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"email":"fixture@example.org","aud":"client","scope":"openid https://www.googleapis.com/auth/notebook.readonly","expires_in":"1200"}`)), Header: http.Header{}}, nil
	})}
	info, err := Inspect(t.Context(), oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "private-token"}), client)
	if err != nil {
		t.Fatal(err)
	}
	if !info.NotebookRead || info.NotebookWrite || info.ExpiresInSeconds != 1200 {
		t.Fatalf("info=%+v", info)
	}
	data, err := json.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "private-token") {
		t.Fatal("token leaked into diagnostic output")
	}
	client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return nil, &url.Error{Op: "Get", URL: r.URL.String(), Err: errors.New("offline")}
	})
	_, err = Inspect(t.Context(), oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "private-token"}), client)
	if err == nil || strings.Contains(err.Error(), "private-token") {
		t.Fatalf("unsafe network error: %v", err)
	}
}
