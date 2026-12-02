package auth

import (
	"net/url"
	"strings"
	"testing"
)

func FuzzParseRedirect(f *testing.F) {
	const state = "fuzz-state"
	for _, seed := range []string{
		testRedirect + "?code=good&state=" + state,
		" " + testRedirect + "?code=good&state=" + state + " \n",
		testRedirect + "?error=access_denied&state=" + state,
		testRedirect + "?state=" + state,
		testRedirect + "?code=a&code=b&state=" + state,
		"http://user@127.0.0.1:45678/oauth/callback?code=good&state=" + state,
		"http://127.0.0.1:45678@evil.example/oauth/callback?code=good&state=" + state,
		"https://127.0.0.1:45678/oauth/callback?code=good&state=" + state,
		"http://localhost:45678/oauth/callback?code=good&state=" + state,
		"http://127.0.0.1:45678/oauth/callback/?code=good&state=" + state,
		"http://127.0.0.1:45678/oauth/callback;x?code=good&state=" + state,
		"//127.0.0.1:45678/oauth/callback?code=good&state=" + state,
		"%zz", "good", "",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		code, err := parseRedirect(raw, testRedirect, state)
		if err != nil {
			if code != "" {
				t.Fatalf("returned code %q alongside error %v", code, err)
			}
			return
		}
		if code == "" {
			t.Fatalf("accepted %q without a code", raw)
		}
		u, perr := url.Parse(strings.TrimSpace(raw))
		if perr != nil {
			t.Fatalf("accepted %q, which does not parse: %v", raw, perr)
		}
		if u.Scheme != "http" || u.Host != "127.0.0.1:45678" || u.Path != callbackPath || u.User != nil {
			t.Fatalf("accepted %q for the wrong endpoint: %+v", raw, u)
		}
		if got := u.Query().Get("state"); got != state {
			t.Fatalf("accepted %q with state %q", raw, got)
		}
		if got := u.Query().Get("code"); got != code {
			t.Fatalf("accepted %q but returned code %q, want %q", raw, code, got)
		}
	})
}
