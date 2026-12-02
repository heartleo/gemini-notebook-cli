package notebook

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUploadRejectsOversizeEmptyAndUnsupportedFiles(t *testing.T) {
	t.Parallel()
	client, _ := testClient(t, func(_ http.ResponseWriter, _ *http.Request) { t.Error("invalid upload reached server") })
	path := filepath.Join(t.TempDir(), "paper.pdf")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(MaxUploadBytes + 1); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := client.UploadSource(t.Context(), "n", path, UploadOptions{}); err == nil {
		t.Fatal("oversized upload accepted")
	}
	if err := os.Truncate(path, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := client.UploadSource(t.Context(), "n", path, UploadOptions{}); err == nil {
		t.Fatal("empty upload accepted")
	}
	if _, err := client.UploadSource(t.Context(), "n", path, UploadOptions{MIMEType: "video/mp4"}); err == nil {
		t.Fatal("unsupported type accepted")
	}
	for _, value := range []string{"application/pdf", "image/png", "audio/mpeg", "text/markdown", "video/3gpp"} {
		if _, err := FileType("unknown.bin", value); err != nil {
			t.Errorf("supported MIME rejected: %s: %v", value, err)
		}
	}
	if _, err := FileType("file.exe", ""); err == nil {
		t.Fatal("unknown extension accepted")
	}
}

func TestUploadReportsMissingFilesAndDirectoriesAsInputErrors(t *testing.T) {
	t.Parallel()
	client, _ := testClient(t, func(_ http.ResponseWriter, _ *http.Request) { t.Error("invalid upload reached server") })
	dir := t.TempDir()
	for _, tt := range []struct {
		name, path, want, notWant string
	}{
		{"missing file with a known type", filepath.Join(dir, "missing.pdf"), "not found", ""},
		{"missing file with an unknown type", filepath.Join(dir, "missing.xyz"), "not found", "file type"},
		{"directory", dir, "regular file", "file type"},
	} {
		_, err := client.UploadSource(t.Context(), "n", tt.path, UploadOptions{})
		validation, ok := errors.AsType[*ValidationError](err)
		if !ok {
			t.Errorf("%s: want a validation error, got %v", tt.name, err)
			continue
		}
		if !strings.Contains(validation.Message, tt.want) || (tt.notWant != "" && strings.Contains(validation.Message, tt.notWant)) {
			t.Errorf("%s: message %q", tt.name, validation.Message)
		}
	}
}

func TestClientRejectsUnsafeEndpoint(t *testing.T) {
	t.Parallel()
	for _, endpoint := range []string{"http://example.org", "https://user:password@example.org", "https://example.org/v1", "https://example.org?secret=value", "not-a-url"} {
		_, err := NewClient(Options{Endpoint: endpoint})
		if _, ok := errors.AsType[*ValidationError](err); !ok {
			t.Errorf("accepted %s: %v", endpoint, err)
		}
	}
}
