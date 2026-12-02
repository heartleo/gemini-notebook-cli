package cli

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/oauth2"

	"github.com/heartleo/gemini-notebook-cli/internal/auth"
	"github.com/heartleo/gemini-notebook-cli/internal/redact"
)

type statusOutput struct {
	CredentialOrigin string                  `json:"credentialOrigin"`
	ProjectOrigin    string                  `json:"projectOrigin"`
	Settings         map[string]settingValue `json:"settings"`
}

func whoami(t *testing.T, args []string, environment map[string]string) statusOutput {
	t.Helper()
	result := execute(t, append(args, "whoami"), environment, "", nil, nil)
	if result.code != 0 {
		t.Fatalf("result=%+v", result)
	}
	var status statusOutput
	if err := json.Unmarshal([]byte(result.stdout), &status); err != nil {
		t.Fatalf("%v: %s", err, result.stdout)
	}
	return status
}

func TestWhoamiLabelsEverySettingSource(t *testing.T) {
	t.Parallel()
	config := filepath.Join(t.TempDir(), "config.json")
	environment := map[string]string{"GEMINI_NOTEBOOK_CONFIG": config, "GEMINI_NOTEBOOK_PROJECT": "env-project", auth.ClientSecretFileEnv: "/env/client.json"}
	if result := execute(t, []string{"config", "set", "notebook", "stored"}, environment, "", nil, nil); result.code != 0 {
		t.Fatal(result.stderr)
	}
	status := whoami(t, []string{"--endpoint", "http://127.0.0.1:1"}, environment)
	for name, want := range map[string]settingValue{
		settingProject:          {Value: "env-project", Source: "env"},
		settingNotebook:         {Value: "notebooks/stored", Source: "config"},
		settingEndpoint:         {Value: "http://127.0.0.1:1", Source: "flag"},
		settingClientSecretFile: {Value: "/env/client.json", Source: "env"},
		settingAuth:             {Value: "auto", Source: "default"},
		settingConfig:           {Value: config, Source: "env"},
		settingAccessToken:      {Source: "unset"},
	} {
		if got := status.Settings[name]; got != want {
			t.Errorf("%s = %+v, want %+v", name, got, want)
		}
	}
	status = whoami(t, []string{"--project", "flag-project", "--notebook", "flag-notebook"}, environment)
	if status.Settings[settingProject].Source != "flag" || status.Settings[settingNotebook].Source != "flag" {
		t.Fatalf("flags must win: %+v", status.Settings)
	}
}

func TestWhoamiNeverRevealsAccessTokenValue(t *testing.T) {
	t.Parallel()
	result := execute(t, []string{"--access-token", "flag-token-value-1", "whoami"}, map[string]string{"GEMINI_NOTEBOOK_ACCESS_TOKEN": "env-token-value-2"}, "", nil, nil)
	if result.code != 0 || strings.Contains(result.stdout, "token-value") || !strings.Contains(result.stdout, `"[set]"`) {
		t.Fatalf("result=%+v", result)
	}
}

func TestClientSecretFileConfigStoresOnlyAbsolutePath(t *testing.T) {
	t.Parallel()
	environment := map[string]string{"GEMINI_NOTEBOOK_CONFIG": filepath.Join(t.TempDir(), "config.json")}
	result := execute(t, []string{"config", "set", "client-secret-file", "client.json"}, environment, "", nil, nil)
	absolute, err := filepath.Abs("client.json")
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(absolute)
	if err != nil {
		t.Fatal(err)
	}
	if result.code != 0 || !strings.Contains(result.stdout, string(encoded)) {
		t.Fatalf("result=%+v", result)
	}
	if status := whoami(t, nil, environment); status.Settings[settingClientSecretFile].Source != "config" {
		t.Fatalf("settings=%+v", status.Settings)
	}
}

func TestLoginWithoutClientIsAUsageError(t *testing.T) {
	t.Parallel()
	result := execute(t, []string{"auth", "login", "--no-browser"}, nil, "", nil, nil)
	if result.code != 2 || !strings.Contains(result.stderr, "--client-secret") {
		t.Fatalf("result=%+v", result)
	}
	if strings.Contains(result.stderr, "blocked") || strings.Contains(result.stdout, "https://accounts.google.com") {
		t.Fatalf("login must not reach Google without an OAuth client: %+v", result)
	}
}

func TestPrintAccessTokenFormats(t *testing.T) {
	t.Parallel()
	const token = "print-token-value-123"
	redact.Register(token) // proves this command is the deliberate exception to redaction
	resolveKind := func(kind, project string) func(context.Context, auth.Options) (auth.Credentials, error) {
		return func(context.Context, auth.Options) (auth.Credentials, error) {
			return auth.Credentials{Kind: kind, Project: project, TokenSource: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: token})}, nil
		}
	}
	resolve := func(project string) func(context.Context, auth.Options) (auth.Credentials, error) {
		return resolveKind("token", project)
	}
	if result := execute(t, []string{"auth", "print-access-token"}, nil, "", resolve(""), nil); result.code != 0 || result.stdout != token+"\n" {
		t.Fatalf("raw result=%+v", result)
	}
	result := execute(t, []string{"auth", "print-access-token", "--format", "headers"}, nil, "", resolve("quota-project"), nil)
	var headers map[string]string
	if err := json.Unmarshal([]byte(result.stdout), &headers); err != nil || headers["Authorization"] != "Bearer "+token || headers["x-goog-user-project"] != "quota-project" {
		t.Fatalf("headers result=%+v err=%v", result, err)
	}
	result = execute(t, []string{"auth", "print-access-token", "--format", "json"}, nil, "", resolve("quota-project"), nil)
	var payload map[string]any
	if err := json.Unmarshal([]byte(result.stdout), &payload); err != nil || payload["accessToken"] != token || payload["tokenType"] != "Bearer" {
		t.Fatalf("json result=%+v err=%v", result, err)
	}
	for _, args := range [][]string{
		{"--dry-run", "auth", "print-access-token"},
		{"auth", "print-access-token", "--format", "xml"},
	} {
		if result := execute(t, args, nil, "", resolve(""), nil); result.code != 2 || strings.Contains(result.stdout+result.stderr, token) {
			t.Fatalf("args=%v result=%+v", args, result)
		}
	}
	// Google requires x-goog-user-project only with ADC; other credentials omit it.
	for _, kind := range []string{"oauth", "token"} {
		result = execute(t, []string{"auth", "print-access-token", "--format", "headers"}, nil, "", resolveKind(kind, ""), nil)
		headers = nil
		if err := json.Unmarshal([]byte(result.stdout), &headers); err != nil || result.code != 0 || headers["Authorization"] != "Bearer "+token {
			t.Fatalf("%s headers result=%+v err=%v", kind, result, err)
		}
		if _, present := headers["x-goog-user-project"]; present {
			t.Fatalf("%s headers carry a project header without a project: %v", kind, headers)
		}
	}
	result = execute(t, []string{"auth", "print-access-token", "--format", "headers"}, nil, "", resolveKind("adc", ""), nil)
	if result.code != 2 || strings.Contains(result.stdout+result.stderr, token) {
		t.Fatalf("adc headers without a project result=%+v", result)
	}
}

func TestErrorOutputMasksCredentials(t *testing.T) {
	t.Parallel()
	const token = "tok-echoed-by-server-123"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"rejected `+token+`"}}`)
	}))
	defer server.Close()
	for _, output := range []string{"json", "text"} {
		result := execute(t, []string{"--output", output, "--endpoint", server.URL, "--access-token", token, "notebooks", "get", "n"}, nil, "", nil, nil)
		if result.code != 1 || strings.Contains(result.stderr, token) || !strings.Contains(result.stderr, redact.Placeholder) {
			t.Fatalf("%s result=%+v", output, result)
		}
	}
}
