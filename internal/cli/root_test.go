package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"golang.org/x/oauth2"

	"github.com/heartleo/gemini-notebook-cli/internal/auth"
	"github.com/heartleo/gemini-notebook-cli/notebook"
)

type commandResult struct {
	code   int
	stdout string
	stderr string
}

func execute(t *testing.T, args []string, environment map[string]string, input string, resolve func(context.Context, auth.Options) (auth.Credentials, error), inspect func(context.Context, oauth2.TokenSource) (auth.TokenInfo, error)) commandResult {
	t.Helper()
	var out, diagnostics bytes.Buffer
	if environment == nil {
		environment = map[string]string{}
	}
	if environment["GEMINI_NOTEBOOK_CONFIG"] == "" {
		environment["GEMINI_NOTEBOOK_CONFIG"] = filepath.Join(t.TempDir(), "config.json")
	}
	if resolve == nil {
		resolve = func(_ context.Context, options auth.Options) (auth.Credentials, error) {
			return auth.Credentials{Kind: "token", Project: fallback(options.Project, "test-project"), TokenSource: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "fixture-secret"})}, nil
		}
	}
	code := Execute(t.Context(), args, Runtime{In: strings.NewReader(input), Out: &out, Err: &diagnostics,
		Env: func(key string) string { return environment[key] }, Resolve: resolve, Inspect: inspect})
	return commandResult{code: code, stdout: out.String(), stderr: diagnostics.String()}
}

func TestDryRunAllRESTCommandsWithoutCredentialLookup(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "paper.pdf")
	if err := os.WriteFile(file, []byte("%PDF fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := [][]string{
		{"notebooks", "create", "--title", "Research"}, {"notebooks", "get", "n"}, {"notebooks", "list", "--all"},
		{"notebooks", "rename", "n", "--title", "New"}, {"sources", "add", "n", "--url", "https://example.org"},
		{"sources", "add", "n", "--text-file", "-", "--markdown"}, {"sources", "get", "notebooks/n/sources/s"},
		{"sources", "list", "n", "--all"}, {"sources", "wait", "notebooks/n/sources/s"},
		{"sources", "upload", "n", file}, {"sources", "upload", "n", file, "--resumable"},
	}
	for _, args := range cases {
		t.Run(strings.Join(args[:2], " ")+fmt.Sprint(len(args)), func(t *testing.T) {
			t.Parallel()
			result := execute(t, append([]string{"--dry-run"}, args...), nil, "# Evidence", func(context.Context, auth.Options) (auth.Credentials, error) {
				t.Error("dry-run resolved credentials")
				return auth.Credentials{}, fmt.Errorf("unexpected auth")
			}, nil)
			if result.code != 0 {
				t.Fatalf("code=%d stderr=%s", result.code, result.stderr)
			}
			var plan notebook.Plan
			if err := json.Unmarshal([]byte(result.stdout), &plan); err != nil || plan.Method == "" {
				t.Fatalf("plan=%s err=%v", result.stdout, err)
			}
			if strings.Contains(result.stdout, "fixture-secret") || strings.Contains(result.stdout, "Bearer") {
				t.Fatal("credential in request plan")
			}
		})
	}
}

// hostile contains an escape sequence, a C1 control (U+009B acts as CSI on some
// terminals), a bell, a newline, and a bidirectional override.
const hostile = "x\x1b[2Jy\u009b31mz\x07w\nv\u202ev"

func hasTerminalControls(text string) bool {
	for _, r := range text {
		if (r < 0x20 && r != '\n') || (r >= 0x7f && r <= 0x9f) || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) {
			return true
		}
	}
	return false
}

func TestTextOutputStripsTerminalControlsFromServerFields(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		body, _ := json.Marshal(map[string]any{
			"notebooks":     []map[string]string{{"name": "notebooks/a" + hostile, "displayName": "t" + hostile, "createTime": "2026" + hostile}},
			"sources":       []map[string]string{{"name": "notebooks/a/sources/b" + hostile, "state": "ACTIVE" + hostile, "displayName": "s" + hostile}},
			"nextPageToken": "tok" + hostile,
		})
		_, _ = w.Write(body)
	}))
	defer server.Close()
	for _, args := range [][]string{{"notebooks", "list"}, {"sources", "list", "n"}} {
		result := execute(t, append([]string{"--output", "text", "--endpoint", server.URL}, args...), nil, "", nil, nil)
		if result.code != 0 {
			t.Fatalf("%v: %+v", args, result)
		}
		if hasTerminalControls(result.stdout) {
			t.Errorf("%v: control characters reached the terminal: %q", args, result.stdout)
		}
		if !strings.Contains(result.stdout, "tok") {
			t.Errorf("%v: output lost the page token: %q", args, result.stdout)
		}
	}
}

func TestTextErrorsStripTerminalControlsFromServerMessages(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		body, _ := json.Marshal(map[string]any{"error": map[string]any{"code": 400, "status": "INVALID_ARGUMENT", "message": "bad request " + hostile}})
		_, _ = w.Write(body)
	}))
	defer server.Close()
	result := execute(t, []string{"--output", "text", "--endpoint", server.URL, "notebooks", "get", "n"}, nil, "", nil, nil)
	if result.code != 1 || !strings.Contains(result.stderr, "bad request") {
		t.Fatalf("result=%+v", result)
	}
	if hasTerminalControls(strings.TrimSuffix(result.stderr, "\n")) {
		t.Errorf("control characters reached stderr: %q", result.stderr)
	}
	if got := strings.Count(result.stderr, "\n"); got != 1 {
		t.Errorf("an injected newline split the error line (%d newlines): %q", got, result.stderr)
	}
	// JSON mode stays escaped by the encoder.
	result = execute(t, []string{"--endpoint", server.URL, "notebooks", "get", "n"}, nil, "", nil, nil)
	if hasTerminalControls(strings.TrimSuffix(result.stderr, "\n")) {
		t.Errorf("JSON error carried raw control characters: %q", result.stderr)
	}
}

func TestTerminalControlFiltersKeepOrdinaryText(t *testing.T) {
	t.Parallel()
	for _, text := range []string{"Research notes", "罗马帝国的崛起与衰亡史", "café naïve", "emoji 🎉 ok", "https://example.org/a?b=1&c=<d>"} {
		if got := safeText(text); got != text {
			t.Errorf("safeText(%q) = %q", text, got)
		}
		encoded := []byte(`{"title":"` + text + `"}`)
		if got := escapeJSONControls(encoded); string(got) != string(encoded) {
			t.Errorf("escapeJSONControls changed ordinary text: %q -> %q", encoded, got)
		}
	}
	input := []byte("\"a\u009bb\u202ec\"")
	want := `"a\u009bb\u202ec"`
	if got := string(escapeJSONControls(input)); got != want {
		t.Errorf("controls were not escaped: %q, want %q", got, want)
	}
}

func TestSourceCreatedNoticeStripsTerminalControls(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		body, _ := json.Marshal(map[string]string{"name": "notebooks/n/sources/s" + hostile, "state": "PROCESSING"})
		_, _ = w.Write(body)
	}))
	defer server.Close()
	for _, output := range []string{"text", "json"} {
		result := execute(t, []string{"--output", output, "--endpoint", server.URL, "sources", "add", "n", "--text", "hi", "--wait", "--wait-timeout", "1s"}, nil, "", nil, nil)
		if !strings.Contains(result.stderr, "source") {
			t.Fatalf("%s: no notice on stderr: %+v", output, result)
		}
		if hasTerminalControls(strings.ReplaceAll(result.stderr, "\n", "")) {
			t.Errorf("%s: control characters reached stderr: %q", output, result.stderr)
		}
	}
}

func TestRESTExecutionAndStdoutSeparation(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-secret" {
			t.Error("missing token")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"name":"notebooks/n","displayName":"Research"}`)
	}))
	defer server.Close()
	result := execute(t, []string{"--endpoint", server.URL, "notebooks", "create", "--title", "Research"}, nil, "", nil, nil)
	if result.code != 0 || result.stderr != "" {
		t.Fatalf("result=%+v", result)
	}
	var value notebook.Notebook
	if err := json.Unmarshal([]byte(result.stdout), &value); err != nil || value.Name != "notebooks/n" {
		t.Fatalf("stdout=%s err=%v", result.stdout, err)
	}
}

func TestUnusableTextFilesAreUsageErrors(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, tt := range []struct{ name, path, want string }{
		{"missing file", filepath.Join(dir, "missing.md"), "not found"},
		{"directory", dir, "regular file"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			result := execute(t, []string{"--dry-run", "sources", "add", "n", "--text-file", tt.path}, nil, "", nil, nil)
			if result.code != 2 || !strings.Contains(result.stderr, tt.want) {
				t.Fatalf("result=%+v", result)
			}
		})
	}
}

func TestQuotaProjectIsOptionalExceptWithADC(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"oauth", "token"} {
		t.Run(kind+" omits the project header", func(t *testing.T) {
			t.Parallel()
			var sawProjectHeader atomic.Bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if _, present := r.Header["X-Goog-User-Project"]; present {
					sawProjectHeader.Store(true)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"name":"notebooks/n","displayName":"Research"}`)
			}))
			defer server.Close()
			resolve := func(context.Context, auth.Options) (auth.Credentials, error) {
				return auth.Credentials{Kind: kind, TokenSource: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "fixture-secret"})}, nil
			}
			result := execute(t, []string{"--endpoint", server.URL, "notebooks", "get", "n"}, nil, "", resolve, nil)
			if result.code != 0 || result.stderr != "" {
				t.Fatalf("result=%+v", result)
			}
			if sawProjectHeader.Load() {
				t.Fatal("request carried x-goog-user-project although no project was selected")
			}
		})
	}
	t.Run("adc requires a project", func(t *testing.T) {
		t.Parallel()
		resolve := func(context.Context, auth.Options) (auth.Credentials, error) {
			return auth.Credentials{Kind: "adc", TokenSource: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "fixture-secret"})}, nil
		}
		result := execute(t, []string{"notebooks", "get", "n"}, nil, "", resolve, nil)
		if result.code != 2 || !strings.Contains(result.stderr, "quota project is required") {
			t.Fatalf("result=%+v", result)
		}
	})
}

func TestAPIErrorExitCodesAndPermissionHints(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ status, code int }{{401, 3}, {403, 3}, {404, 4}, {429, 5}, {503, 1}} {
		t.Run(fmt.Sprint(tt.status), func(t *testing.T) {
			t.Parallel()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = fmt.Fprintf(w, `{"error":{"code":%d,"status":"TEST","message":"Service unavailable","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"SERVICE_DISABLED"}]}}`, tt.status)
			}))
			defer server.Close()
			result := execute(t, []string{"--endpoint", server.URL, "--retries", "0", "notebooks", "list"}, nil, "", nil, nil)
			if result.code != tt.code || result.stdout != "" {
				t.Fatalf("result=%+v", result)
			}
			var envelope map[string]any
			if err := json.Unmarshal([]byte(result.stderr), &envelope); err != nil {
				t.Fatalf("stderr=%s", result.stderr)
			}
			if !strings.Contains(result.stderr, "Enable notebook.googleapis.com") || strings.Contains(result.stderr, "fixture-secret") {
				t.Fatalf("diagnostics=%s", result.stderr)
			}
		})
	}
}

func TestUsageErrors(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"unknown"}, {"notebooks", "get"}, {"--missing-flag"}, {"--output", "xml", "notebooks", "list"},
		{"--dry-run", "sources", "add", "n"}, {"--dry-run", "sources", "add", "n", "--url", "https://example.org", "--text", "x"},
		{"--dry-run", "notebooks", "rename", "n"}, {"--no-interactive", "auth", "login"},
		{"--dry-run", "sources", "add", "n", "--text", "x", "--poll-interval", "1ms"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			t.Parallel()
			result := execute(t, args, nil, "", nil, nil)
			if result.code != 2 {
				t.Fatalf("expected usage code 2, result=%+v", result)
			}
		})
	}
}

func TestWhoamiPrecedenceAndNoTokenDisclosure(t *testing.T) {
	t.Parallel()
	for _, flag := range []bool{false, true} {
		args := []string{"whoami"}
		expected, origin := "env-secret", "env"
		if flag {
			args = append(args, "--access-token", "flag-secret")
			expected, origin = "flag-secret", "flag"
		}
		result := execute(t, args, map[string]string{"GEMINI_NOTEBOOK_ACCESS_TOKEN": "env-secret"}, "",
			func(_ context.Context, options auth.Options) (auth.Credentials, error) {
				if options.AccessToken != expected {
					t.Errorf("token precedence=%q", options.AccessToken)
				}
				return auth.Credentials{Kind: "token", Project: "project"}, nil
			}, func(context.Context, oauth2.TokenSource) (auth.TokenInfo, error) {
				t.Error("offline whoami inspected token remotely")
				return auth.TokenInfo{}, nil
			})
		if result.code != 0 || !strings.Contains(result.stdout, `"credentialOrigin": "`+origin+`"`) || strings.Contains(result.stdout, "-secret") {
			t.Fatalf("result=%+v", result)
		}
	}
}

func TestWhoamiChecksObservedScopeBeforeAPIRequest(t *testing.T) {
	t.Parallel()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = io.WriteString(w, `{"notebooks":[]}`)
	}))
	defer server.Close()
	inspect := func(context.Context, oauth2.TokenSource) (auth.TokenInfo, error) {
		return auth.TokenInfo{Email: "fixture@example.org", Scopes: []string{notebook.ReadonlyScope}, NotebookRead: true}, nil
	}
	result := execute(t, []string{"--endpoint", server.URL, "whoami", "--check"}, nil, "", nil, inspect)
	if result.code != 0 || !strings.Contains(result.stdout, `"apiReadChecked": true`) || !strings.Contains(result.stdout, `"writeOperationChecked": false`) {
		t.Fatalf("result=%+v", result)
	}
	if requests.Load() != 1 {
		t.Fatalf("API checks=%d", requests.Load())
	}
	result = execute(t, []string{"--endpoint", server.URL, "whoami", "--check", "--require-write"}, nil, "", nil, inspect)
	if result.code != 3 || requests.Load() != 1 {
		t.Fatalf("write scope not enforced: %+v requests=%d", result, requests.Load())
	}
}

func TestConfigDefaultsAndFlagOverrides(t *testing.T) {
	t.Parallel()
	environment := map[string]string{"GEMINI_NOTEBOOK_CONFIG": filepath.Join(t.TempDir(), "config.json")}
	if result := execute(t, []string{"config", "set", "notebook", "n"}, environment, "", nil, nil); result.code != 0 {
		t.Fatal(result.stderr)
	}
	result := execute(t, []string{"sources", "list", "--dry-run"}, environment, "", nil, nil)
	if result.code != 0 || !strings.Contains(result.stdout, "/v1/notebooks/n/sources") {
		t.Fatalf("result=%+v", result)
	}
	result = execute(t, []string{"sources", "list", "--notebook", "override", "--dry-run"}, environment, "", nil, nil)
	if result.code != 0 || !strings.Contains(result.stdout, "/v1/notebooks/override/sources") {
		t.Fatalf("result=%+v", result)
	}
}

func TestWaitTimeoutPreservesCreatedSourceHandle(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"name":"notebooks/n/sources/s","state":"PROCESSING"}`)
	}))
	defer server.Close()
	result := execute(t, []string{"--endpoint", server.URL, "sources", "add", "n", "--text", "evidence", "--wait", "--wait-timeout", "20ms"}, nil, "", nil, nil)
	if result.code != 124 || !strings.Contains(result.stderr, "notebooks/n/sources/s") || result.stdout != "" {
		t.Fatalf("result=%+v", result)
	}
}

func TestHelpDoesNotPrintEnvironmentToken(t *testing.T) {
	t.Parallel()
	result := execute(t, []string{"--help"}, map[string]string{"GEMINI_NOTEBOOK_ACCESS_TOKEN": "hidden-environment-token"}, "", nil, nil)
	if result.code != 0 || strings.Contains(result.stdout, "hidden-environment-token") {
		t.Fatalf("result=%+v", result)
	}
}
