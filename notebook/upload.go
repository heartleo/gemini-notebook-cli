package notebook

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/heartleo/gemini-notebook-cli/internal/redact"
)

// UploadOptions selects Google's simple or two-request resumable protocol.
type UploadOptions struct {
	DisplayName string
	MIMEType    string
	Resumable   bool
}

// FileType uses a deterministic extension map, independent of OS MIME registries.
func FileType(name, explicit string) (string, error) {
	if explicit != "" {
		value, _, err := mime.ParseMediaType(explicit)
		if err != nil {
			return "", &ValidationError{Message: "invalid upload MIME type"}
		}
		if supportedMIME(value) {
			return value, nil
		}
		return "", &ValidationError{Message: "unsupported upload MIME type"}
	}
	types := map[string]string{
		".pdf": "application/pdf", ".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
		".pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
		".odt":  "application/vnd.oasis.opendocument.text", ".epub": "application/epub+zip", ".rtf": "application/rtf",
		".hwp": "application/x-hwp", ".hwpx": "application/hwp+zip", ".csv": "text/csv", ".txt": "text/plain", ".md": "text/markdown",
		".mp3": "audio/mpeg", ".wav": "audio/wav", ".m4a": "audio/mp4", ".ogg": "audio/ogg", ".flac": "audio/flac",
		".aac": "audio/aac", ".opus": "audio/opus", ".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg",
		".webp": "image/webp", ".gif": "image/gif", ".tif": "image/tiff", ".tiff": "image/tiff", ".3gp": "video/3gpp", ".3g2": "video/3gpp2",
	}
	if value := types[strings.ToLower(filepath.Ext(name))]; value != "" {
		return value, nil
	}
	return "", &ValidationError{Message: "unknown file type; provide a supported --mime-type"}
}

func supportedMIME(value string) bool {
	if strings.HasPrefix(value, "audio/") || strings.HasPrefix(value, "image/") {
		return true
	}
	switch value {
	case "application/pdf", "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
		"application/vnd.openxmlformats-officedocument.presentationml.presentation", "application/vnd.oasis.opendocument.text",
		"application/epub+zip", "application/rtf", "text/rtf", "application/x-hwp", "application/x-hwp-v5",
		"application/haansofthwp", "application/hwp+zip", "text/csv", "text/plain", "text/markdown", "application/x-ogg", "video/3gpp", "video/3gpp2":
		return true
	default:
		return false
	}
}

// UploadSource uploads a local file as a new source of a notebook. The file must
// be a nonempty regular file of at most MaxUploadBytes. Its type comes from
// options.MIMEType or the file extension; see FileType. With options.Resumable
// it uses the two-request resumable protocol, and the second request carries no
// credentials; otherwise one request streams the file. The returned source may
// not be ACTIVE yet: use WaitSource to wait for it. With a DryRun option it
// reports the plan and returns a zero Source. Uploads are not retried.
func (c *Client) UploadSource(ctx context.Context, parent, filePath string, options UploadOptions) (Source, error) {
	parent, err := NormalizeNotebook(parent)
	if err != nil {
		return Source{}, err
	}
	if err := validateTitle(options.DisplayName, false); err != nil {
		return Source{}, err
	}
	// Check the local file before guessing its type, so a missing path or a
	// directory is reported as what it is rather than as an unknown extension.
	file, err := os.Open(filePath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Source{}, &ValidationError{Message: "upload file not found: " + filePath}
		}
		return Source{}, fmt.Errorf("open upload file: %w", err)
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil {
		return Source{}, fmt.Errorf("inspect upload file: %w", err)
	}
	if !stat.Mode().IsRegular() || stat.Size() <= 0 || stat.Size() > MaxUploadBytes {
		return Source{}, &ValidationError{Message: "upload must be a nonempty regular file no larger than 200 MiB"}
	}
	contentType, err := FileType(filePath, options.MIMEType)
	if err != nil {
		return Source{}, err
	}
	path := "/upload/v1/" + parent + "/sources:upload"
	query := url.Values{}
	if !options.Resumable {
		query.Set("uploadType", "media")
		if options.DisplayName != "" {
			query.Set("source.displayName", options.DisplayName)
		}
	}
	if c.plan != nil {
		var body []byte
		if options.Resumable {
			body, err = json.Marshal(map[string]any{"source": map[string]string{"displayName": options.DisplayName}})
			if err != nil {
				return Source{}, fmt.Errorf("encode upload metadata: %w", err)
			}
		}
		err = c.plan(Plan{Method: http.MethodPost, URL: c.requestURL(path, query), Body: body, File: filePath,
			MIMEType: contentType, Size: stat.Size(), Resumable: options.Resumable, Project: c.project})
		return Source{}, err
	}
	uploadURL := c.requestURL(path, query)
	if options.Resumable {
		body, err := json.Marshal(map[string]any{"source": map[string]string{"displayName": options.DisplayName}})
		if err != nil {
			return Source{}, fmt.Errorf("encode upload metadata: %w", err)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, uploadURL, bytes.NewReader(body))
		if err != nil {
			return Source{}, fmt.Errorf("create upload session request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Goog-Upload-Protocol", "resumable")
		req.Header.Set("X-Goog-Upload-Command", "start")
		req.Header.Set("X-Goog-Upload-Header-Content-Length", strconv.FormatInt(stat.Size(), 10))
		req.Header.Set("X-Goog-Upload-Header-Content-Type", contentType)
		resp, err := c.send(req, userCredentials)
		if err != nil {
			return Source{}, err
		}
		uploadURL = resp.Header.Get("X-Goog-Upload-URL")
		// The server-granted URL authorizes the upload by itself; never let it reach a diagnostic.
		redact.Register(uploadURL)
		if err := decodeResponse(resp, nil); err != nil {
			return Source{}, err
		}
		u, err := url.Parse(uploadURL)
		if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" ||
			(u.Scheme != "https" && !(u.Scheme == "http" && c.endpoint.Scheme == "http" && u.Host == c.endpoint.Host)) {
			return Source{}, errors.New("server returned an invalid upload session URL")
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, uploadURL, io.LimitReader(file, stat.Size()))
	if err != nil {
		return Source{}, errors.New("create file upload request")
	}
	req.ContentLength = stat.Size()
	req.Header.Set("Content-Type", contentType)
	if options.Resumable {
		req.Header.Set("X-Goog-Upload-Command", "upload, finalize")
		req.Header.Set("X-Goog-Upload-Offset", "0")
	}
	// The returned URL is itself a credential. Use the bare transport without OAuth.
	authentication := userCredentials
	if options.Resumable {
		authentication = authorizedUploadURL
	}
	resp, err := c.send(req, authentication)
	if err != nil {
		return Source{}, err
	}
	var envelope struct {
		Source Source `json:"source"`
	}
	if err := decodeResponse(resp, &envelope); err != nil {
		return Source{}, err
	}
	if envelope.Source.Name == "" {
		return Source{}, errors.New("upload response did not contain a source resource")
	}
	return envelope.Source, nil
}
