package auth

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
	"golang.org/x/oauth2"

	"github.com/heartleo/gemini-notebook-cli/internal/redact"
)

// These tests replace package-level seams, so they are not parallel.
func TestKeyringTimeoutDisablesTheStoreForTheProcess(t *testing.T) {
	previousTimeout, previousGet, previousDisabled := keyringTimeout, keyringGet, keyringDisabled.Load()
	block := make(chan struct{})
	t.Cleanup(func() {
		close(block)
		keyringTimeout, keyringGet = previousTimeout, previousGet
		keyringDisabled.Store(previousDisabled)
	})
	keyringTimeout = 20 * time.Millisecond
	keyringDisabled.Store(false)
	keyringGet = func(string, string) (string, error) {
		<-block // a locked credential store waiting on an unlock prompt
		return "", nil
	}
	if _, err := (KeyringStore{}).Load(); !errors.Is(err, errKeyringTimeout) {
		t.Fatalf("hung store was not abandoned: %v", err)
	}
	started := time.Now()
	if _, err := (KeyringStore{}).Load(); !errors.Is(err, errKeyringTimeout) || time.Since(started) > 10*time.Millisecond {
		t.Fatalf("a disabled store must fail immediately: %v after %s", err, time.Since(started))
	}
	// Auto resolution must not stop at an unavailable store: the failure is not an authentication *Error.
	if _, ok := errors.AsType[*Error](errKeyringTimeout); ok {
		t.Fatal("timeout would abort auto resolution before ADC")
	}
	_, err := Resolve(t.Context(), Options{Mode: "oauth", Store: KeyringStore{}})
	if authErr, ok := errors.AsType[*Error](err); !ok || !strings.Contains(authErr.Message, "OAuth credentials unavailable") {
		t.Fatalf("err=%v", err)
	}
	if err := (KeyringStore{}).Save(&Saved{Token: &oauth2.Token{AccessToken: "t"}, ClientID: "id"}); err == nil || strings.Contains(err.Error(), "did not respond") {
		t.Fatalf("save must report the safe store error: %v", err)
	}
}

// Probe also replaces package-level seams, so it is not parallel.
func TestProbeReportsWhetherTheStoreAnswers(t *testing.T) {
	previousTimeout, previousGet, previousDisabled := keyringTimeout, keyringGet, keyringDisabled.Load()
	block := make(chan struct{})
	t.Cleanup(func() {
		close(block)
		keyringTimeout, keyringGet = previousTimeout, previousGet
		keyringDisabled.Store(previousDisabled)
	})
	for _, tt := range []struct {
		name string
		get  func(string, string) (string, error)
		ok   bool
	}{
		{"no entry yet is available", func(string, string) (string, error) { return "", keyring.ErrNotFound }, true},
		{"existing entry is available", func(string, string) (string, error) { return "{}", nil }, true},
		{"no backend is unavailable", func(string, string) (string, error) { return "", errors.New("secret service not running") }, false},
		{"hung store is unavailable", func(string, string) (string, error) { <-block; return "", nil }, false},
	} {
		keyringTimeout = 20 * time.Millisecond
		keyringDisabled.Store(false)
		keyringGet = tt.get
		err := (KeyringStore{}).Probe()
		if tt.ok {
			if err != nil {
				t.Fatalf("%s: %v", tt.name, err)
			}
			continue
		}
		authErr, isAuth := errors.AsType[*Error](err)
		if !isAuth || !strings.Contains(authErr.Message, "OS credential store unavailable") || !strings.Contains(authErr.Message, "--auth adc") {
			t.Fatalf("%s: err=%v", tt.name, err)
		}
		if strings.Contains(authErr.Message, "secret service not running") {
			t.Fatalf("%s: backend detail leaked into the message: %v", tt.name, err)
		}
	}
}

func TestResolvedTokensAreRegisteredForRedaction(t *testing.T) {
	redact.Reset()
	t.Cleanup(redact.Reset)
	credentials, err := Resolve(t.Context(), Options{Mode: "token", AccessToken: "ya29.resolved-token-value", Project: "p"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := credentials.TokenSource.Token(); err != nil {
		t.Fatal(err)
	}
	if got := redact.Scrub("Authorization: Bearer ya29.resolved-token-value"); strings.Contains(got, "resolved-token") {
		t.Fatalf("token not registered: %q", got)
	}
}
