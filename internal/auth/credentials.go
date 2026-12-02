// Package auth resolves explicit tokens, OS-keyring OAuth, or Google ADC.
package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zalando/go-keyring"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"

	"github.com/heartleo/gemini-notebook-cli/internal/redact"
	"github.com/heartleo/gemini-notebook-cli/notebook"
)

const keyringService = "gemini-notebook-cli"

// keyringTimeout bounds every OS credential-store call. A locked store can wait
// forever on an unlock prompt nobody answers (for example headless Linux over
// D-Bus). After one timeout the store is treated as unavailable for the rest of
// the process, so auto resolution can fall through to ADC.
var keyringTimeout = 2 * time.Second

var (
	keyringDisabled   atomic.Bool
	errKeyringTimeout = errors.New("OS credential store did not respond in time")
	// Seams for tests; production uses the real OS credential store.
	keyringGet    = keyring.Get
	keyringSet    = keyring.Set
	keyringDelete = keyring.Delete
)

func keyringCall(call func() error) error {
	if keyringDisabled.Load() {
		return errKeyringTimeout
	}
	done := make(chan error, 1)
	go func() { done <- call() }()
	select {
	case err := <-done:
		return err
	case <-time.After(keyringTimeout):
		keyringDisabled.Store(true)
		return errKeyringTimeout
	}
}

// Error identifies authentication failures without exposing provider bodies.
type Error struct{ Message string }

func (e *Error) Error() string { return e.Message }

// Saved holds credentials only in an operating-system credential store.
type Saved struct {
	Token        *oauth2.Token `json:"token"`
	ClientID     string        `json:"clientId"`
	ClientSecret string        `json:"clientSecret"`
	Scopes       []string      `json:"scopes"`
	Project      string        `json:"project,omitempty"`
}

// Store is the credential persistence boundary consumed by OAuth resolution.
type Store interface {
	Load() (*Saved, error)
	Save(*Saved) error
	Delete() error
}

type KeyringStore struct{}

var _ Store = KeyringStore{}

func (KeyringStore) Load() (*Saved, error) {
	var value string
	get := keyringGet // read the seam here: an abandoned call must not touch package state later
	err := keyringCall(func() (err error) {
		value, err = get(keyringService, "oauth")
		return err
	})
	if err != nil {
		return nil, err
	}
	var saved Saved
	if err := json.Unmarshal([]byte(value), &saved); err != nil {
		return nil, &Error{Message: "stored OAuth credentials are invalid; run auth login again"}
	}
	if saved.Token == nil || saved.ClientID == "" {
		return nil, &Error{Message: "stored OAuth credentials are incomplete; run auth login again"}
	}
	return &saved, nil
}

func (KeyringStore) Save(saved *Saved) error {
	data, err := json.Marshal(saved)
	if err != nil {
		return fmt.Errorf("encode credentials: %w", err)
	}
	set := keyringSet
	if err := keyringCall(func() error { return set(keyringService, "oauth", string(data)) }); err != nil {
		return &Error{Message: "OS credential store unavailable; unlock it or use --auth adc / GEMINI_NOTEBOOK_ACCESS_TOKEN"}
	}
	return nil
}

// Probe reports whether the OS credential store answers, by reading this CLI's
// own entry; an entry that does not exist yet counts as available. Login calls
// it first so that a host without a usable store fails before the browser
// consent step instead of after it.
func (KeyringStore) Probe() error {
	get := keyringGet
	err := keyringCall(func() error {
		_, err := get(keyringService, "oauth")
		return err
	})
	if err == nil || errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return &Error{Message: "OS credential store unavailable, so a login could not be saved; unlock it, or skip auth login and use --auth adc / GEMINI_NOTEBOOK_ACCESS_TOKEN"}
}

func (KeyringStore) Delete() error {
	del := keyringDelete
	err := keyringCall(func() error { return del(keyringService, "oauth") })
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	if err != nil {
		return &Error{Message: "could not remove credentials from the OS credential store"}
	}
	return nil
}

type Options struct {
	Mode        string
	AccessToken string
	Project     string
	Store       Store
}

type Credentials struct {
	TokenSource oauth2.TokenSource
	Kind        string
	Project     string
	Scopes      []string
}

// Resolve selects credentials and wraps their token source so that every token
// it yields is registered for redaction before it can reach any diagnostic.
func Resolve(ctx context.Context, options Options) (Credentials, error) {
	credentials, err := resolve(ctx, options)
	if err != nil {
		return credentials, err
	}
	credentials.TokenSource = &registeringSource{source: credentials.TokenSource}
	return credentials, nil
}

type registeringSource struct{ source oauth2.TokenSource }

var _ oauth2.TokenSource = (*registeringSource)(nil)

func (s *registeringSource) Token() (*oauth2.Token, error) {
	token, err := s.source.Token()
	if err == nil {
		redact.Register(token.AccessToken)
		redact.Register(token.RefreshToken)
	}
	return token, err
}

func resolve(ctx context.Context, options Options) (Credentials, error) {
	if options.Store == nil {
		options.Store = KeyringStore{}
	}
	mode := options.Mode
	if mode == "oauth2" {
		mode = "oauth"
	}
	if mode == "" {
		mode = "auto"
	}
	if mode == "token" || (mode == "auto" && options.AccessToken != "") {
		if options.AccessToken == "" {
			return Credentials{}, &Error{Message: "GEMINI_NOTEBOOK_ACCESS_TOKEN is empty"}
		}
		return Credentials{TokenSource: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: options.AccessToken}), Kind: "token", Project: options.Project}, nil
	}
	if mode == "oauth" || mode == "auto" {
		saved, err := options.Store.Load()
		if err == nil {
			project := options.Project
			if project == "" {
				project = saved.Project
			}
			config := oauth2.Config{ClientID: saved.ClientID, ClientSecret: saved.ClientSecret, Endpoint: google.Endpoint, Scopes: saved.Scopes}
			base := config.TokenSource(ctx, saved.Token)
			source := &persistingSource{source: base, store: options.Store, saved: *saved}
			return Credentials{TokenSource: source, Kind: "oauth", Project: project, Scopes: append([]string(nil), saved.Scopes...)}, nil
		}
		if _, malformed := errors.AsType[*Error](err); malformed {
			return Credentials{}, err
		}
		if mode == "oauth" {
			return Credentials{}, &Error{Message: "OAuth credentials unavailable; run auth login or unlock the OS credential store"}
		}
	}
	if mode != "auto" && mode != "adc" {
		return Credentials{}, &notebook.ValidationError{Message: "auth must be auto, oauth, adc, or token"}
	}
	credentials, err := google.FindDefaultCredentials(ctx, notebook.Scope)
	if err != nil {
		if ctx.Err() != nil {
			return Credentials{}, ctx.Err()
		}
		return Credentials{}, &Error{Message: "no usable credentials; run auth login, set GEMINI_NOTEBOOK_ACCESS_TOKEN, or configure ADC with the notebook scope"}
	}
	var metadata struct {
		QuotaProjectID string `json:"quota_project_id"`
	}
	_ = json.Unmarshal(credentials.JSON, &metadata)
	project := options.Project
	if project == "" {
		project = metadata.QuotaProjectID
	}
	if project == "" {
		project = credentials.ProjectID
	}
	return Credentials{TokenSource: credentials.TokenSource, Kind: "adc", Project: project}, nil
}

type persistingSource struct {
	mu     sync.Mutex
	source oauth2.TokenSource
	store  Store
	saved  Saved
}

var _ oauth2.TokenSource = (*persistingSource)(nil)

func (s *persistingSource) Token() (*oauth2.Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	token, err := s.source.Token()
	if err != nil {
		return nil, &Error{Message: "OAuth refresh failed; run auth login again"}
	}
	if token.AccessToken != s.saved.Token.AccessToken || token.RefreshToken != s.saved.Token.RefreshToken || !token.Expiry.Equal(s.saved.Token.Expiry) {
		tokenCopy := *token
		updated := s.saved
		updated.Token = &tokenCopy
		if err := s.store.Save(&updated); err != nil {
			return nil, err
		}
		s.saved = updated
	}
	return token, nil
}
