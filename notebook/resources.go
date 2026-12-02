package notebook

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// NormalizeNotebook accepts an ID or its canonical resource name.
func NormalizeNotebook(name string) (string, error) {
	if !strings.HasPrefix(name, "notebooks/") {
		name = "notebooks/" + name
	}
	if !regexp.MustCompile(`^notebooks/[A-Za-z0-9_-]+$`).MatchString(name) {
		return "", &ValidationError{Message: "notebook must be an ID or notebooks/ID"}
	}
	return name, nil
}

func validateSource(name string) error {
	if !regexp.MustCompile(`^notebooks/[A-Za-z0-9_-]+/sources/[A-Za-z0-9_-]+$`).MatchString(name) {
		return &ValidationError{Message: "source must be notebooks/ID/sources/ID"}
	}
	return nil
}

func validateTitle(title string, required bool) error {
	if !utf8.ValidString(title) || utf8.RuneCountInString(title) > 500 || (required && strings.TrimSpace(title) == "") {
		return &ValidationError{Message: "title must be valid UTF-8, at most 500 characters, and nonblank when required"}
	}
	return nil
}

// CreateNotebook creates a notebook. The title may be empty; otherwise it must
// be valid UTF-8 and at most 500 characters.
func (c *Client) CreateNotebook(ctx context.Context, title string) (Notebook, error) {
	if err := validateTitle(title, false); err != nil {
		return Notebook{}, err
	}
	var out Notebook
	err := c.doJSON(ctx, http.MethodPost, "/v1/notebooks", nil, Notebook{DisplayName: title}, &out)
	return out, err
}

// GetNotebook returns the notebook with the given ID or resource name
// (notebooks/ID).
func (c *Client) GetNotebook(ctx context.Context, name string) (Notebook, error) {
	name, err := NormalizeNotebook(name)
	if err != nil {
		return Notebook{}, err
	}
	var out Notebook
	err = c.doJSON(ctx, http.MethodGet, "/v1/"+name, nil, nil, &out)
	return out, err
}

// RenameNotebook changes only the display title of a notebook. The title must
// be nonblank, valid UTF-8, and at most 500 characters.
func (c *Client) RenameNotebook(ctx context.Context, name, title string) (Notebook, error) {
	name, err := NormalizeNotebook(name)
	if err != nil {
		return Notebook{}, err
	}
	if err := validateTitle(title, true); err != nil {
		return Notebook{}, err
	}
	var out Notebook
	err = c.doJSON(ctx, http.MethodPatch, "/v1/"+name, url.Values{"updateMask": {"displayName"}}, Notebook{Name: name, DisplayName: title}, &out)
	return out, err
}

func listQuery(options ListOptions) (url.Values, error) {
	if options.PageSize < 0 || options.PageSize > 100 {
		return nil, &ValidationError{Message: "page size must be between 1 and 100 (or 0 for the server default)"}
	}
	query := url.Values{}
	if options.PageSize > 0 {
		query.Set("pageSize", strconv.Itoa(options.PageSize))
	}
	if options.PageToken != "" {
		query.Set("pageToken", options.PageToken)
	}
	if options.Filter != "" {
		query.Set("filter", options.Filter)
	}
	return query, nil
}

// ListNotebooks returns one page of notebooks. With options.All it follows every
// page and returns them together, and it fails if the server repeats a page
// token. A PageSize of 0 uses the server default; the maximum is 100.
func (c *Client) ListNotebooks(ctx context.Context, options ListOptions) (NotebookPage, error) {
	query, err := listQuery(options)
	if err != nil {
		return NotebookPage{}, err
	}
	out := NotebookPage{Notebooks: []Notebook{}}
	seen := map[string]bool{}
	for {
		var page NotebookPage
		if err := c.doJSON(ctx, http.MethodGet, "/v1/notebooks", query, nil, &page); err != nil {
			return NotebookPage{}, err
		}
		out.Notebooks = append(out.Notebooks, page.Notebooks...)
		out.NextPageToken = page.NextPageToken
		if !options.All || page.NextPageToken == "" {
			return out, nil
		}
		if seen[page.NextPageToken] {
			return NotebookPage{}, fmt.Errorf("server repeated a pagination token")
		}
		seen[page.NextPageToken] = true
		query.Set("pageToken", page.NextPageToken)
	}
}

// CreateSource adds a source to a notebook from exactly one of a public HTTPS
// URL or inline text; see SourceInput. The service ingests asynchronously, so
// the returned source may not be ACTIVE yet: use WaitSource to wait for it. A
// failed call is not retried, because an uncertain response could otherwise
// create a duplicate source.
func (c *Client) CreateSource(ctx context.Context, parent string, input SourceInput) (Source, error) {
	parent, err := NormalizeNotebook(parent)
	if err != nil {
		return Source{}, err
	}
	if err := validateTitle(input.DisplayName, false); err != nil {
		return Source{}, err
	}
	if (input.URL == "") == (input.Text == nil) {
		return Source{}, &ValidationError{Message: "provide exactly one URL or text input"}
	}
	body := map[string]any{}
	if input.DisplayName != "" {
		body["displayName"] = input.DisplayName
	}
	if input.URL != "" {
		u, err := url.Parse(input.URL)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
			return Source{}, &ValidationError{Message: "source URL must be a public HTTPS URL"}
		}
		if input.MIMEType != "" {
			return Source{}, &ValidationError{Message: "mime type is only used with text input"}
		}
		body["webContent"] = map[string]string{"url": input.URL}
	} else {
		if len(*input.Text) == 0 || len(*input.Text) > MaxInlineBytes || !utf8.ValidString(*input.Text) {
			return Source{}, &ValidationError{Message: "inline text must be nonempty UTF-8 and at most 1,000,000 bytes"}
		}
		if input.MIMEType != "" && input.MIMEType != "text/plain" && input.MIMEType != "text/markdown" {
			return Source{}, &ValidationError{Message: "text mime type must be text/plain or text/markdown"}
		}
		body["textContent"] = map[string]string{"content": *input.Text}
		if input.MIMEType != "" {
			body["mimeType"] = input.MIMEType
		}
	}
	var out Source
	err = c.doJSON(ctx, http.MethodPost, "/v1/"+parent+"/sources", nil, body, &out)
	return out, err
}

// GetSource returns the metadata of a source by its resource name
// (notebooks/ID/sources/ID). It does not return the ingested text.
func (c *Client) GetSource(ctx context.Context, name string) (Source, error) {
	if err := validateSource(name); err != nil {
		return Source{}, err
	}
	var out Source
	err := c.doJSON(ctx, http.MethodGet, "/v1/"+name, nil, nil, &out)
	return out, err
}

// ListSources returns one page of a notebook's sources, or all of them with
// options.All. The API has no filter for sources, so options.Filter must be
// empty.
func (c *Client) ListSources(ctx context.Context, parent string, options ListOptions) (SourcePage, error) {
	parent, err := NormalizeNotebook(parent)
	if err != nil {
		return SourcePage{}, err
	}
	if options.Filter != "" {
		return SourcePage{}, &ValidationError{Message: "source listing does not support a filter"}
	}
	query, err := listQuery(options)
	if err != nil {
		return SourcePage{}, err
	}
	out := SourcePage{Sources: []Source{}}
	seen := map[string]bool{}
	for {
		var page SourcePage
		if err := c.doJSON(ctx, http.MethodGet, "/v1/"+parent+"/sources", query, nil, &page); err != nil {
			return SourcePage{}, err
		}
		out.Sources = append(out.Sources, page.Sources...)
		out.NextPageToken = page.NextPageToken
		if !options.All || page.NextPageToken == "" {
			return out, nil
		}
		if seen[page.NextPageToken] {
			return SourcePage{}, fmt.Errorf("server repeated a pagination token")
		}
		seen[page.NextPageToken] = true
		query.Set("pageToken", page.NextPageToken)
	}
}

// WaitSource returns only after ACTIVE or a terminal state. Context bounds both
// polling and HTTP requests; it can be used to resume a previously created source.
func (c *Client) WaitSource(ctx context.Context, name string, interval time.Duration) (Source, error) {
	if interval <= 0 {
		return Source{}, &ValidationError{Message: "poll interval must be positive"}
	}
	for {
		source, err := c.GetSource(ctx, name)
		if err != nil {
			return Source{}, err
		}
		switch source.State {
		case "ACTIVE":
			return source, nil
		case "FAILED", "DELETING":
			return source, &ProcessingError{Source: source}
		case "PROCESSING":
		default:
			return source, fmt.Errorf("source %s has unknown processing state %q", name, source.State)
		}
		if err := sleep(ctx, interval); err != nil {
			return source, err
		}
	}
}
