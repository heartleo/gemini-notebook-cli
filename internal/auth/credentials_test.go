package auth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

type memoryStore struct {
	mu      sync.Mutex
	saved   *Saved
	loads   int
	writes  int
	loadErr error
	saveErr error
}

func (s *memoryStore) Load() (*Saved, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loads++
	if s.loadErr != nil {
		return nil, s.loadErr
	}
	savedCopy := *s.saved
	token := *s.saved.Token
	savedCopy.Token = &token
	savedCopy.Scopes = append([]string(nil), s.saved.Scopes...)
	return &savedCopy, nil
}

func (s *memoryStore) Save(saved *Saved) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes++
	if s.saveErr != nil {
		return s.saveErr
	}
	savedCopy := *saved
	token := *saved.Token
	savedCopy.Token = &token
	s.saved = &savedCopy
	return nil
}

func (s *memoryStore) Delete() error { s.mu.Lock(); defer s.mu.Unlock(); s.saved = nil; return nil }

func TestTokenPrecedenceDoesNotTouchStoredCredentials(t *testing.T) {
	t.Parallel()
	store := &memoryStore{loadErr: errors.New("backend locked")}
	credentials, err := Resolve(t.Context(), Options{Mode: "auto", AccessToken: "explicit-token", Project: "project", Store: store})
	if err != nil {
		t.Fatal(err)
	}
	token, err := credentials.TokenSource.Token()
	if err != nil || token.AccessToken != "explicit-token" || credentials.Kind != "token" || store.loads != 0 {
		t.Fatalf("resolution failed: %+v %v", credentials, err)
	}
}

func TestOAuthResolutionAndSafeFailure(t *testing.T) {
	t.Parallel()
	store := &memoryStore{saved: &Saved{ClientID: "id", ClientSecret: "secret", Project: "saved-project", Scopes: []string{"scope"}, Token: &oauth2.Token{AccessToken: "access", Expiry: time.Now().Add(time.Hour)}}}
	credentials, err := Resolve(t.Context(), Options{Mode: "oauth", Store: store})
	if err != nil || credentials.Project != "saved-project" || credentials.Kind != "oauth" {
		t.Fatalf("credentials=%+v err=%v", credentials, err)
	}
	credentials.Scopes[0] = "modified"
	if store.saved.Scopes[0] != "scope" {
		t.Fatal("caller mutated stored scopes")
	}
	store.loadErr = errors.New("backend-private-error")
	_, err = Resolve(t.Context(), Options{Mode: "oauth", Store: store})
	if _, ok := errors.AsType[*Error](err); !ok || strings.Contains(err.Error(), "backend-private-error") {
		t.Fatalf("unsafe auth error: %v", err)
	}
}

func TestRefreshedTokenPersistsAndRetriesFailedSave(t *testing.T) {
	t.Parallel()
	store := &memoryStore{saveErr: errors.New("locked")}
	source := &persistingSource{source: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "new", RefreshToken: "refresh", Expiry: time.Now().Add(time.Hour)}),
		store: store, saved: Saved{ClientID: "id", Token: &oauth2.Token{AccessToken: "old"}}}
	if _, err := source.Token(); err == nil {
		t.Fatal("failed persistence was ignored")
	}
	store.saveErr = nil
	if _, err := source.Token(); err != nil {
		t.Fatal(err)
	}
	if store.writes != 2 || store.saved == nil || store.saved.Token.AccessToken != "new" {
		t.Fatalf("refresh not durably retried: writes=%d", store.writes)
	}
	if _, err := source.Token(); err != nil {
		t.Fatal(err)
	}
	if store.writes != 2 {
		t.Fatal("unchanged token was saved again")
	}
}

type writeFunc func([]byte) (int, error)

func (f writeFunc) Write(data []byte) (int, error) { return f(data) }

func TestLoginPKCEStateAndTokenStorage(t *testing.T) {
	t.Parallel()
	verifiers := make(chan string, 1)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		if r.Form.Get("code") != "auth-code" || r.Form.Get("grant_type") != "authorization_code" {
			t.Error("invalid token exchange")
		}
		verifiers <- r.Form.Get("code_verifier")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"access-token","refresh_token":"refresh-token","token_type":"Bearer","expires_in":3600}`)
	}))
	defer provider.Close()
	store := &memoryStore{}
	var challenge string
	writer := writeFunc(func(data []byte) (int, error) {
		if !strings.Contains(string(data), "Open this URL") {
			return len(data), nil // paste instructions follow the authorization URL
		}
		lines := strings.Split(strings.TrimSpace(string(data)), "\n")
		parsed, err := url.Parse(lines[len(lines)-1])
		if err != nil {
			return 0, err
		}
		query := parsed.Query()
		challenge = query.Get("code_challenge")
		if query.Get("code_challenge_method") != "S256" || query.Get("access_type") != "offline" {
			t.Error("missing PKCE/offline parameters")
		}
		callback, err := url.Parse(query.Get("redirect_uri"))
		if err != nil {
			return 0, err
		}
		if !strings.HasPrefix(callback.Host, "127.0.0.1:") {
			t.Error("callback is not loopback")
		}
		values := url.Values{"state": {"wrong"}, "code": {"auth-code"}}
		callback.RawQuery = values.Encode()
		response, err := http.Get(callback.String())
		if err != nil {
			return 0, err
		}
		_ = response.Body.Close()
		if response.StatusCode != 400 {
			t.Error("wrong OAuth state was accepted")
		}
		values.Set("state", query.Get("state"))
		callback.RawQuery = values.Encode()
		response, err = http.Get(callback.String())
		if err != nil {
			return 0, err
		}
		_ = response.Body.Close()
		if response.StatusCode != 200 {
			t.Error("valid callback was rejected")
		}
		return len(data), nil
	})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	config := &oauth2.Config{ClientID: "id", ClientSecret: "secret", Scopes: []string{"scope"}, Endpoint: oauth2.Endpoint{AuthURL: "https://example.org/auth", TokenURL: provider.URL, AuthStyle: oauth2.AuthStyleInParams}}
	err := loginLoopback(ctx, config, LoginOptions{NoBrowser: true, Input: strings.NewReader(""), Store: store, Output: writer, Project: "project"})
	if err != nil {
		t.Fatal(err)
	}
	verifier := <-verifiers
	digest := sha256.Sum256([]byte(verifier))
	if base64.RawURLEncoding.EncodeToString(digest[:]) != challenge {
		t.Error("PKCE verifier does not match challenge")
	}
	if store.saved == nil || store.saved.Token.RefreshToken != "refresh-token" || store.saved.Project != "project" {
		t.Fatal("OAuth credentials not saved")
	}
}

func TestLoginCancellationShutsDownCallbackServer(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	config := &oauth2.Config{ClientID: "id", Endpoint: oauth2.Endpoint{AuthURL: "https://example.org/auth"}}
	err := loginLoopback(ctx, config, LoginOptions{NoBrowser: true, Input: strings.NewReader(""), Store: &memoryStore{}, Output: io.Discard})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err=%v", err)
	}
	if _, err := url.Parse(config.RedirectURL); err != nil {
		t.Fatal(err)
	}
	if response, err := http.Get(config.RedirectURL); err == nil {
		_ = response.Body.Close()
		t.Fatal("callback listener survived cancellation")
	}
}

func ExampleOptions() {
	options := Options{Mode: "token", AccessToken: "provided-by-caller", Project: "my-project"}
	fmt.Println(options.Mode, options.AccessToken != "", options.Project)
	// Output: token true my-project
}
