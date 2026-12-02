// Package notebook implements the public Gemini Notebook v1 REST API.
package notebook

import (
	"encoding/json"
	"fmt"
)

const (
	// DefaultEndpoint is the origin of the Gemini Notebook REST API.
	DefaultEndpoint = "https://notebook.googleapis.com"
	// Scope grants read and write access to notebooks and sources.
	Scope = "https://www.googleapis.com/auth/notebook"
	// ReadonlyScope grants read-only access to notebooks and sources.
	ReadonlyScope = "https://www.googleapis.com/auth/notebook.readonly"
	// MaxInlineBytes is the largest inline text source, in bytes.
	MaxInlineBytes = 1_000_000
	// MaxUploadBytes is the largest file UploadSource accepts, in bytes.
	MaxUploadBytes int64 = 200 * 1024 * 1024
)

// Notebook is a persistent collection of sources.
type Notebook struct {
	Name        string `json:"name,omitempty"`
	DisplayName string `json:"displayName,omitempty"`
	CreateTime  string `json:"createTime,omitempty"`
}

// Source contains metadata, not the ingested full text or generated answers.
type Source struct {
	Name        string  `json:"name,omitempty"`
	DisplayName string  `json:"displayName,omitempty"`
	MIMEType    string  `json:"mimeType,omitempty"`
	State       string  `json:"state,omitempty"`
	CreateTime  string  `json:"createTime,omitempty"`
	OriginalURL string  `json:"originalUrl,omitempty"`
	Error       *Status `json:"error,omitempty"`
}

// Status is Google's canonical error representation.
type Status struct {
	Code    int               `json:"code,omitzero"`
	Message string            `json:"message,omitempty"`
	Status  string            `json:"status,omitempty"`
	Details []json.RawMessage `json:"details,omitempty"`
}

// APIError preserves the service status and structured details for callers.
type APIError struct {
	HTTPStatus int    `json:"httpStatus"`
	Status     Status `json:"error"`
}

func (e *APIError) Error() string {
	return fmt.Sprintf("notebook API: HTTP %d %s: %s", e.HTTPStatus, e.Status.Status, e.Status.Message)
}

// ValidationError reports input rejected before any network request.
type ValidationError struct{ Message string }

func (e *ValidationError) Error() string { return e.Message }

// CredentialsError reports that the token source could not provide a usable
// access token.
type CredentialsError struct{ Message string }

func (e *CredentialsError) Error() string { return e.Message }

// ProcessingError is a terminal source processing failure.
type ProcessingError struct{ Source Source }

func (e *ProcessingError) Error() string {
	message := ""
	if e.Source.Error != nil {
		message = ": " + e.Source.Error.Message
	}
	return fmt.Sprintf("source %s reached %s%s", e.Source.Name, e.Source.State, message)
}

// ListOptions controls a single page unless All is true.
type ListOptions struct {
	PageSize  int
	PageToken string
	Filter    string
	All       bool
}

// NotebookPage is one page of notebooks. NextPageToken is empty on the last
// page; a list made with ListOptions.All returns every notebook in one page.
type NotebookPage struct {
	Notebooks     []Notebook `json:"notebooks"`
	NextPageToken string     `json:"nextPageToken,omitempty"`
}

// SourcePage is one page of sources. NextPageToken is empty on the last page;
// a list made with ListOptions.All returns every source in one page.
type SourcePage struct {
	Sources       []Source `json:"sources"`
	NextPageToken string   `json:"nextPageToken,omitempty"`
}

// SourceInput contains exactly one of URL or Text. A pointer permits empty text
// to be distinguished from an omitted field; empty input is rejected locally.
type SourceInput struct {
	DisplayName string
	URL         string
	Text        *string
	MIMEType    string
}

// Plan describes an offline request without credentials or authorized upload URLs.
type Plan struct {
	Method    string          `json:"method"`
	URL       string          `json:"url"`
	Body      json.RawMessage `json:"body,omitempty"`
	File      string          `json:"file,omitempty"`
	MIMEType  string          `json:"mimeType,omitempty"`
	Size      int64           `json:"size,omitzero"`
	Resumable bool            `json:"resumable,omitzero"`
	Project   string          `json:"quotaProject,omitempty"`
}
