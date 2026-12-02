package notebook

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

func testClient(t *testing.T, handler http.HandlerFunc) (*Client, *httptest.Server) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client, err := NewClient(Options{Endpoint: server.URL, Project: "quota-project",
		TokenSource: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "test-secret"}), MaxRetries: 2})
	if err != nil {
		t.Fatal(err)
	}
	return client, server
}

func writeJSON(t *testing.T, w http.ResponseWriter, value any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(value); err != nil {
		t.Error(err)
	}
}

func TestNotebookAndSourceProtocol(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		method   string
		path     string
		query    url.Values
		body     string
		response string
		call     func(context.Context, *Client) error
	}{
		{name: "create notebook", method: "POST", path: "/v1/notebooks", body: `{"displayName":"Research"}`, response: `{"name":"notebooks/n1","displayName":"Research"}`,
			call: func(ctx context.Context, c *Client) error { _, err := c.CreateNotebook(ctx, "Research"); return err }},
		{name: "get notebook", method: "GET", path: "/v1/notebooks/n1", response: `{"name":"notebooks/n1"}`,
			call: func(ctx context.Context, c *Client) error { _, err := c.GetNotebook(ctx, "n1"); return err }},
		{name: "rename", method: "PATCH", path: "/v1/notebooks/n1", query: url.Values{"updateMask": {"displayName"}}, body: `{"name":"notebooks/n1","displayName":"New title"}`, response: `{"name":"notebooks/n1","displayName":"New title"}`,
			call: func(ctx context.Context, c *Client) error {
				_, err := c.RenameNotebook(ctx, "n1", "New title")
				return err
			}},
		{name: "web", method: "POST", path: "/v1/notebooks/n1/sources", body: `{"displayName":"Museum","webContent":{"url":"https://example.org/item"}}`, response: `{"name":"notebooks/n1/sources/s1","state":"PROCESSING"}`,
			call: func(ctx context.Context, c *Client) error {
				_, err := c.CreateSource(ctx, "n1", SourceInput{DisplayName: "Museum", URL: "https://example.org/item"})
				return err
			}},
		{name: "markdown", method: "POST", path: "/v1/notebooks/n1/sources", body: `{"mimeType":"text/markdown","textContent":{"content":"# Evidence"}}`, response: `{"name":"notebooks/n1/sources/s1","state":"ACTIVE"}`,
			call: func(ctx context.Context, c *Client) error {
				_, err := c.CreateSource(ctx, "n1", SourceInput{Text: new("# Evidence"), MIMEType: "text/markdown"})
				return err
			}},
		{name: "get source", method: "GET", path: "/v1/notebooks/n1/sources/s1", response: `{"name":"notebooks/n1/sources/s1","state":"ACTIVE"}`,
			call: func(ctx context.Context, c *Client) error {
				_, err := c.GetSource(ctx, "notebooks/n1/sources/s1")
				return err
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var calls atomic.Int32
			client, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != tt.method || r.URL.Path != tt.path || r.URL.Query().Encode() != tt.query.Encode() {
					t.Errorf("request %s %s, want %s %s?%s", r.Method, r.URL, tt.method, tt.path, tt.query.Encode())
				}
				if r.Header.Get("Authorization") != "Bearer test-secret" || r.Header.Get("x-goog-user-project") != "quota-project" {
					t.Error("missing credential or quota header")
				}
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
				}
				if tt.body != "" {
					var got, want any
					_ = json.Unmarshal(body, &got)
					_ = json.Unmarshal([]byte(tt.body), &want)
					if fmt.Sprint(got) != fmt.Sprint(want) {
						t.Errorf("body %s, want %s", body, tt.body)
					}
				}
				_, _ = io.WriteString(w, tt.response)
			})
			if err := tt.call(t.Context(), client); err != nil {
				t.Fatal(err)
			}
			if calls.Load() != 1 {
				t.Fatalf("calls=%d", calls.Load())
			}
		})
	}
}

func TestPagination(t *testing.T) {
	t.Parallel()
	client, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("pageSize") != "1" {
			t.Error("lost page size")
		}
		if r.URL.Query().Get("pageToken") == "" {
			writeJSON(t, w, NotebookPage{Notebooks: []Notebook{{Name: "notebooks/n1"}}, NextPageToken: "next + /"})
			return
		}
		if r.URL.Query().Get("pageToken") != "next + /" {
			t.Error("page token encoding")
		}
		writeJSON(t, w, NotebookPage{Notebooks: []Notebook{{Name: "notebooks/n2"}}})
	})
	page, err := client.ListNotebooks(t.Context(), ListOptions{PageSize: 1, All: true})
	if err != nil || len(page.Notebooks) != 2 || page.NextPageToken != "" {
		t.Fatalf("page=%+v err=%v", page, err)
	}
}

func TestSourcePaginationCycle(t *testing.T) {
	t.Parallel()
	client, _ := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, SourcePage{Sources: []Source{{Name: "notebooks/n1/sources/s1"}}, NextPageToken: "same"})
	})
	_, err := client.ListSources(t.Context(), "n1", ListOptions{All: true})
	if err == nil || !strings.Contains(err.Error(), "pagination") {
		t.Fatalf("error=%v", err)
	}
}

func TestValidationDoesNotSendRequests(t *testing.T) {
	t.Parallel()
	client, _ := testClient(t, func(_ http.ResponseWriter, _ *http.Request) { t.Error("invalid input sent to server") })
	cases := []func() error{
		func() error { _, err := client.GetNotebook(t.Context(), "../escape"); return err },
		func() error { _, err := client.GetSource(t.Context(), "notebooks/n/sources/s/extra"); return err },
		func() error { _, err := client.RenameNotebook(t.Context(), "n", " "); return err },
		func() error { _, err := client.CreateNotebook(t.Context(), strings.Repeat("x", 501)); return err },
		func() error {
			_, err := client.CreateSource(t.Context(), "n", SourceInput{URL: "http://example.org"})
			return err
		},
		func() error {
			_, err := client.CreateSource(t.Context(), "n", SourceInput{URL: "https://example.org", Text: new("text")})
			return err
		},
		func() error {
			_, err := client.CreateSource(t.Context(), "n", SourceInput{Text: new(strings.Repeat("x", MaxInlineBytes+1))})
			return err
		},
		func() error { _, err := client.ListSources(t.Context(), "n", ListOptions{PageSize: 101}); return err },
	}
	for i, call := range cases {
		if _, ok := errors.AsType[*ValidationError](call()); !ok {
			t.Errorf("case %d: expected ValidationError", i)
		}
	}
}

func TestRetriesOnlyReads(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	client, _ := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(503)
			writeJSON(t, w, map[string]any{"error": Status{Status: "UNAVAILABLE", Message: "later"}})
			return
		}
		writeJSON(t, w, Notebook{Name: "notebooks/n"})
	})
	if _, err := client.GetNotebook(t.Context(), "n"); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Errorf("read calls=%d", calls.Load())
	}
	calls.Store(0)
	if _, err := client.CreateNotebook(t.Context(), "Research"); err == nil {
		t.Fatal("expected create failure")
	}
	if calls.Load() != 1 {
		t.Errorf("create was retried: %d", calls.Load())
	}
}

func TestRetryHonorsCancellationAndLongCooldown(t *testing.T) {
	t.Parallel()
	client, _ := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(429)
		writeJSON(t, w, map[string]any{"error": Status{Status: "RESOURCE_EXHAUSTED", Message: "quota"}})
	})
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	_, err := client.GetNotebook(ctx, "n")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err=%v", err)
	}
	delay := retryDelay(http.Header{"Retry-After": []string{"120"}}, &APIError{}, 0)
	if delay < 120*time.Second {
		t.Errorf("Retry-After ignored: %v", delay)
	}
	delay = retryDelay(nil, &APIError{Status: Status{Details: []json.RawMessage{json.RawMessage(`{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":"3s"}`)}}}, 0)
	if delay < 3*time.Second {
		t.Errorf("RetryInfo ignored: %v", delay)
	}
}

func TestWaitSourceLifecycle(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"ACTIVE", "FAILED", "DELETING", "UNKNOWN"} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			var calls atomic.Int32
			client, _ := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
				current := "PROCESSING"
				if calls.Add(1) > 1 {
					current = state
				}
				writeJSON(t, w, Source{Name: "notebooks/n/sources/s", State: current})
			})
			out, err := client.WaitSource(t.Context(), "notebooks/n/sources/s", time.Millisecond)
			if state == "ACTIVE" {
				if err != nil || out.State != state {
					t.Fatalf("%+v %v", out, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected failure for %s", state)
			}
			if state != "UNKNOWN" {
				if _, ok := errors.AsType[*ProcessingError](err); !ok {
					t.Fatalf("error=%v", err)
				}
			}
		})
	}
}

func TestUploadProtocols(t *testing.T) {
	t.Parallel()
	for _, resumable := range []bool{false, true} {
		t.Run(fmt.Sprint(resumable), func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "source.pdf")
			content := []byte("%PDF-1.7\nfixture\n")
			if err := os.WriteFile(path, content, 0o600); err != nil {
				t.Fatal(err)
			}
			var calls atomic.Int32
			var origin string
			client, server := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.URL.Path == "/upload-session" {
					if r.Header.Get("Authorization") != "" || r.Header.Get("x-goog-user-project") != "" {
						t.Error("credential leaked to authorized upload URL")
					}
					if r.Header.Get("X-Goog-Upload-Command") != "upload, finalize" || r.Header.Get("X-Goog-Upload-Offset") != "0" {
						t.Error("finalize headers")
					}
				} else {
					if r.URL.Path != "/upload/v1/notebooks/n/sources:upload" {
						t.Errorf("upload path=%s", r.URL.Path)
					}
					if r.Header.Get("Authorization") != "Bearer test-secret" {
						t.Error("first upload request missing token")
					}
					if resumable {
						if r.Header.Get("X-Goog-Upload-Protocol") != "resumable" || r.Header.Get("X-Goog-Upload-Header-Content-Length") != fmt.Sprint(len(content)) {
							t.Error("start headers")
						}
						w.Header().Set("X-Goog-Upload-URL", origin+"/upload-session?session-secret=never-log")
						writeJSON(t, w, map[string]any{})
						return
					}
					if r.URL.Query().Get("uploadType") != "media" || r.URL.Query().Get("source.displayName") != "Research PDF" {
						t.Error("simple upload query")
					}
				}
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
				}
				if string(body) != string(content) || r.ContentLength != int64(len(content)) {
					t.Errorf("upload bytes=%q length=%d", body, r.ContentLength)
				}
				writeJSON(t, w, map[string]any{"source": Source{Name: "notebooks/n/sources/s", State: "PROCESSING"}})
			})
			origin = server.URL
			source, err := client.UploadSource(t.Context(), "n", path, UploadOptions{DisplayName: "Research PDF", Resumable: resumable})
			if err != nil || source.Name != "notebooks/n/sources/s" {
				t.Fatalf("source=%+v err=%v", source, err)
			}
			expected := int32(1)
			if resumable {
				expected = 2
			}
			if calls.Load() != expected {
				t.Errorf("calls=%d", calls.Load())
			}
		})
	}
}

func TestDryRunWithoutCredentials(t *testing.T) {
	t.Parallel()
	var plans []Plan
	client, err := NewClient(Options{DryRun: func(plan Plan) error { plans = append(plans, plan); return nil }})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.CreateNotebook(t.Context(), "Research"); err != nil {
		t.Fatal(err)
	}
	if len(plans) != 1 || plans[0].Method != "POST" || strings.Contains(string(plans[0].Body), "Authorization") {
		t.Fatalf("plans=%+v", plans)
	}
}

func TestRedirectDoesNotForwardCredentials(t *testing.T) {
	t.Parallel()
	var destinationCalls atomic.Int32
	destination := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) { destinationCalls.Add(1) }))
	defer destination.Close()
	client, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destination.URL, http.StatusTemporaryRedirect)
	})
	_, err := client.GetNotebook(t.Context(), "n")
	if err == nil || destinationCalls.Load() != 0 {
		t.Fatalf("redirect followed, err=%v", err)
	}
}

func TestRejectEmptyResourceAndNonJSONError(t *testing.T) {
	t.Parallel()
	client, _ := testClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{}`) })
	if _, err := client.GetNotebook(t.Context(), "n"); err == nil {
		t.Fatal("accepted empty notebook")
	}
	empty, _ := testClient(t, func(_ http.ResponseWriter, _ *http.Request) {})
	if _, err := empty.GetNotebook(t.Context(), "n"); err == nil {
		t.Fatal("accepted empty JSON response")
	}
	client, _ = testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(403)
		_, _ = io.WriteString(w, "<html>private diagnostics</html>")
	})
	_, err := client.GetNotebook(t.Context(), "n")
	apiErr, ok := errors.AsType[*APIError](err)
	if !ok || apiErr.HTTPStatus != 403 || strings.Contains(err.Error(), "private diagnostics") {
		t.Fatalf("error=%v", err)
	}
}
