// Package redact masks credentials that a process has resolved or received.
//
// Credentials are registered as they are obtained (access and refresh tokens,
// authorization codes, PKCE verifiers, OAuth client secrets, and server-issued
// resumable upload URLs). Scrub then replaces every registered value, including
// its JSON-escaped and URL-escaped forms, before diagnostics leave the process.
package redact

import (
	"encoding/json"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"
)

// Placeholder replaces every masked credential.
const Placeholder = "[REDACTED]"

// minLength avoids masking short ordinary text. Real credentials are far longer.
const minLength = 6

var (
	mu      sync.RWMutex
	secrets []string
)

// Register records a credential so Scrub can mask it. Values shorter than six
// characters are ignored.
func Register(value string) {
	if utf8.RuneCountInString(value) < minLength {
		return
	}
	forms := []string{value, url.QueryEscape(value), url.PathEscape(value)}
	for _, escapeHTML := range []bool{true, false} {
		var buffer strings.Builder
		encoder := json.NewEncoder(&buffer)
		encoder.SetEscapeHTML(escapeHTML)
		if encoder.Encode(value) == nil {
			encoded := strings.TrimSuffix(buffer.String(), "\n")
			forms = append(forms, encoded[1:len(encoded)-1])
		}
	}
	mu.Lock()
	defer mu.Unlock()
	for _, form := range forms {
		if !slices.Contains(secrets, form) {
			secrets = append(secrets, form)
		}
	}
	// Mask longer values first so a registered substring cannot expose a remainder.
	sort.SliceStable(secrets, func(i, j int) bool { return len(secrets[i]) > len(secrets[j]) })
}

// Scrub replaces every registered credential in text.
func Scrub(text string) string {
	mu.RLock()
	defer mu.RUnlock()
	for _, secret := range secrets {
		text = strings.ReplaceAll(text, secret, Placeholder)
	}
	return text
}

// Reset forgets all registered credentials. Tests use it for isolation.
func Reset() {
	mu.Lock()
	defer mu.Unlock()
	secrets = nil
}
