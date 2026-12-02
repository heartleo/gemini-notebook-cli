package auth

import (
	"encoding/json"
	"fmt"
	"os"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"

	"github.com/heartleo/gemini-notebook-cli/notebook"
)

// ClientSecretFileEnv names the environment variable that selects a Google OAuth
// Desktop client JSON file when --client-secret is not given.
const ClientSecretFileEnv = "GEMINI_NOTEBOOK_CLIENT_SECRET_FILE"

// Release builds inject the maintainer-registered Desktop OAuth application with
//
//	-ldflags "-X github.com/heartleo/gemini-notebook-cli/internal/auth.releaseClientID=... \
//	          -X github.com/heartleo/gemini-notebook-cli/internal/auth.releaseClientSecret=..."
//
// Desktop clients are public clients: the identifier names the application and
// grants no access to any account. Source builds leave both empty, so no
// application identity is implied and login needs an explicit client file.
var (
	releaseClientID     string
	releaseClientSecret string
)

// ReleaseClientConfigured reports whether this binary embeds an OAuth client.
func ReleaseClientConfigured() bool { return releaseClientID != "" }

// ClientSource describes where the OAuth client for a login came from.
type ClientSource string

const (
	ClientFromFile     ClientSource = "client-secret-file"
	ClientFromReleaseB ClientSource = "release-build"
)

// loadClient selects the OAuth client: an explicit JSON file first, then the
// embedded release client. It never falls back to another application's client.
func loadClient(path string, scopes []string) (*oauth2.Config, ClientSource, error) {
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, "", fmt.Errorf("read OAuth client configuration: %w", err)
		}
		// Login redirects to a random loopback port, which only a Desktop app
		// client allows. A Web application client would fail in the browser with
		// redirect_uri_mismatch, so say so before opening it.
		var kind struct {
			Installed json.RawMessage `json:"installed"`
			Web       json.RawMessage `json:"web"`
		}
		if json.Unmarshal(data, &kind) == nil && kind.Installed == nil && kind.Web != nil {
			return nil, "", &Error{Message: "this OAuth client is a Web application; auth login needs a Desktop app client (its JSON starts with \"installed\")"}
		}
		config, err := google.ConfigFromJSON(data, scopes...)
		if err != nil {
			return nil, "", &Error{Message: "invalid Google OAuth desktop client configuration"}
		}
		return config, ClientFromFile, nil
	}
	if releaseClientID == "" {
		return nil, "", &notebook.ValidationError{Message: "this build has no embedded OAuth client. Create a Desktop app OAuth client at " +
			"https://console.cloud.google.com/auth/clients (the README Quick start lists the steps), then run auth login --client-secret FILE, " +
			"set " + ClientSecretFileEnv + ", or run config set client-secret-file FILE to remember it. " +
			"Without a client, use --auth adc or GEMINI_NOTEBOOK_ACCESS_TOKEN"}
	}
	return &oauth2.Config{ClientID: releaseClientID, ClientSecret: releaseClientSecret, Scopes: scopes, Endpoint: google.Endpoint}, ClientFromReleaseB, nil
}
