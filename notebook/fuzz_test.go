package notebook

import (
	"net/url"
	"path"
	"strings"
	"testing"
)

// assertSinglePath fails the test unless name is a plain relative resource
// path of exactly want slash-separated segments that survives URL parsing and
// path cleaning unchanged, so it cannot inject query, fragment, or extra
// path components into a request URL.
func assertSinglePath(t *testing.T, name string, segments int) {
	t.Helper()
	if got := strings.Count(name, "/") + 1; got != segments {
		t.Fatalf("%q has %d path segments, want %d", name, got, segments)
	}
	for _, r := range name {
		ok := r == '/' || r == '_' || r == '-' ||
			'0' <= r && r <= '9' || 'a' <= r && r <= 'z' || 'A' <= r && r <= 'Z'
		if !ok {
			t.Fatalf("%q contains %q outside the resource-name alphabet", name, r)
		}
	}
	u, err := url.Parse("/v1/" + name)
	if err != nil {
		t.Fatalf("%q does not parse as a URL path: %v", name, err)
	}
	if u.Path != "/v1/"+name || u.RawQuery != "" || u.Fragment != "" || u.Host != "" {
		t.Fatalf("%q changes meaning as a URL: %+v", name, u)
	}
	if path.Clean(u.Path) != u.Path {
		t.Fatalf("%q is altered by path cleaning", name)
	}
}

func FuzzNormalizeNotebook(f *testing.F) {
	for _, seed := range []string{
		"abc", "notebooks/abc", "notebooks/", "", "a/b", "a?b=c", "a#b",
		"../x", "notebooks/../x", "a%2Fb", "a\nb", "notebooks/a/sources/b",
		"notebooks/notebooks/a", " a", "a ", "é", "a\x00b",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, name string) {
		got, err := NormalizeNotebook(name)
		if err != nil {
			if got != "" {
				t.Fatalf("returned %q alongside error %v", got, err)
			}
			return
		}
		if !strings.HasPrefix(got, "notebooks/") {
			t.Fatalf("accepted %q as %q without the notebooks/ prefix", name, got)
		}
		assertSinglePath(t, got, 2)
		again, err := NormalizeNotebook(got)
		if err != nil || again != got {
			t.Fatalf("not idempotent: %q -> %q, then %q (%v)", name, got, again, err)
		}
	})
}

func FuzzValidateSource(f *testing.F) {
	for _, seed := range []string{
		"notebooks/a/sources/b", "notebooks/a/sources/", "notebooks/a", "",
		"notebooks/a/sources/b/c", "notebooks/a/sources/../b", "notebooks/a/sources/b?x=1",
		"notebooks/a/sources/b#f", "notebooks/a/sources/b\n", "sources/b",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, name string) {
		if err := validateSource(name); err != nil {
			return
		}
		assertSinglePath(t, name, 4)
	})
}
