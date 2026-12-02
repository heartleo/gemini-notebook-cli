package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/heartleo/gemini-notebook-cli/notebook"
)

func TestTextRenderingDoesNotInjectControlSequences(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		args     []string
		response string
		want     string
	}{
		{args: []string{"notebooks", "get", "n"}, response: `{"name":"notebooks/n","displayName":"Safe\u001b[31m\nTitle"}`, want: "Safe [31m Title"},
		{args: []string{"notebooks", "list"}, response: `{"notebooks":[{"name":"notebooks/n","displayName":"Research"}],"nextPageToken":"next"}`, want: "NEXT_PAGE_TOKEN"},
		{args: []string{"sources", "get", "notebooks/n/sources/s"}, response: `{"name":"notebooks/n/sources/s","state":"ACTIVE","displayName":"Paper"}`, want: "ACTIVE"},
		{args: []string{"sources", "list", "n"}, response: `{"sources":[{"name":"notebooks/n/sources/s","state":"PROCESSING"}],"nextPageToken":"next"}`, want: "PROCESSING"},
	} {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			t.Parallel()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, tt.response) }))
			defer server.Close()
			args := append([]string{"--endpoint", server.URL, "--output", "text"}, tt.args...)
			result := execute(t, args, nil, "", nil, nil)
			if result.code != 0 || !strings.Contains(result.stdout, tt.want) || strings.ContainsRune(result.stdout, '\x1b') {
				t.Fatalf("result=%+v", result)
			}
		})
	}
}

func TestPermissionHints(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ reason, want string }{
		{reason: "ACCESS_TOKEN_SCOPE_INSUFFICIENT", want: "notebook permissions"},
		{reason: "SERVICE_DISABLED", want: "Enable notebook.googleapis.com"},
		{reason: "USER_PROJECT_DENIED", want: "quota project"},
		{reason: "WORKSPACE_ACCOUNT_NOT_SUPPORTED", want: "personal Google Account"},
	} {
		t.Run(tt.reason, func(t *testing.T) {
			t.Parallel()
			detail, err := json.Marshal(map[string]string{"reason": tt.reason})
			if err != nil {
				t.Fatal(err)
			}
			hint := apiHint(&notebook.APIError{HTTPStatus: 403, Status: notebook.Status{Details: []json.RawMessage{detail}}})
			if !strings.Contains(hint, tt.want) {
				t.Fatalf("hint=%s", hint)
			}
		})
	}
	if hint := apiHint(&notebook.APIError{HTTPStatus: 404, Status: notebook.Status{Message: "Account not found for user."}}); !strings.Contains(hint, "notebook.google.com") {
		t.Fatal(hint)
	}
}

func TestAllCompletionFormats(t *testing.T) {
	t.Parallel()
	for _, shell := range []string{"bash", "zsh", "fish", "powershell"} {
		t.Run(shell, func(t *testing.T) {
			t.Parallel()
			result := execute(t, []string{"completion", shell}, nil, "", nil, nil)
			if result.code != 0 || !strings.Contains(result.stdout, "gemini-notebook-cli") {
				t.Fatalf("result=%+v", result)
			}
		})
	}
}
