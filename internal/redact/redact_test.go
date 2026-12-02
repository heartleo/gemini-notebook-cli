package redact

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

func TestScrubMasksEveryEncodedForm(t *testing.T) {
	Reset()
	t.Cleanup(Reset)
	const secret = `ya29.a0/secret+token="x"&<y>`
	Register(secret)
	encoded, err := json.Marshal(secret)
	if err != nil {
		t.Fatal(err)
	}
	for _, form := range []string{secret, string(encoded), url.QueryEscape(secret), url.PathEscape(secret)} {
		if got := Scrub("prefix " + form + " suffix"); strings.Contains(got, "secret") || !strings.Contains(got, Placeholder) {
			t.Fatalf("form %q was not masked: %q", form, got)
		}
	}
}

func TestShortValuesAreIgnored(t *testing.T) {
	Reset()
	t.Cleanup(Reset)
	Register("abc")
	if got := Scrub("abc abc"); got != "abc abc" {
		t.Fatalf("short value masked: %q", got)
	}
}

func TestLongerSecretMaskedBeforeItsSubstring(t *testing.T) {
	Reset()
	t.Cleanup(Reset)
	Register("token-abcdef")
	Register("token-abcdef-extended")
	if got := Scrub("x token-abcdef-extended y"); got != "x "+Placeholder+" y" {
		t.Fatalf("substring leaked a remainder: %q", got)
	}
}
