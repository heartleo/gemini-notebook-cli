package auth

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"

	"github.com/heartleo/gemini-notebook-cli/internal/redact"
	"github.com/heartleo/gemini-notebook-cli/notebook"
)

const (
	callbackPath = "/oauth/callback"
	// maxPasteBytes bounds a pasted redirect URL.
	maxPasteBytes = 16 * 1024
)

// LoginOptions configures an interactive Google OAuth login.
type LoginOptions struct {
	// ClientSecretPath is a Google OAuth Desktop client JSON file. When empty the
	// embedded release client is used, if this build has one.
	ClientSecretPath string
	Project          string
	Readonly         bool
	// NoBrowser prints the authorization URL instead of launching a browser and
	// accepts the pasted redirect URL, for SSH sessions and other remote shells.
	NoBrowser bool
	Store     Store
	Output    io.Writer
	Input     io.Reader
}

// Login performs the authorization-code flow with PKCE and a loopback redirect,
// then stores the resulting credentials. It never uses another application's
// OAuth client.
func Login(ctx context.Context, options LoginOptions) error {
	scope := notebook.Scope
	if options.Readonly {
		scope = notebook.ReadonlyScope
	}
	scopes := []string{"openid", "https://www.googleapis.com/auth/userinfo.email", scope}
	config, _, err := loadClient(options.ClientSecretPath, scopes)
	if err != nil {
		return err
	}
	if config.Endpoint.AuthURL != google.Endpoint.AuthURL || config.Endpoint.TokenURL != google.Endpoint.TokenURL {
		return &Error{Message: "OAuth client configuration must use Google's authorization and token endpoints"}
	}
	redact.Register(config.ClientSecret)
	return loginLoopback(ctx, config, options)
}

type callbackResult struct {
	code string
	err  error
}

var oauthErrorCode = regexp.MustCompile(`^[a-z_]{1,64}$`)

// parseCallback validates the query of an authorization response against the
// expected state and extracts the authorization code.
func parseCallback(query url.Values, state string) (string, error) {
	if subtle.ConstantTimeCompare([]byte(query.Get("state")), []byte(state)) != 1 {
		return "", &Error{Message: "authorization response has an invalid state; start auth login again"}
	}
	if reason := query.Get("error"); reason != "" {
		if oauthErrorCode.MatchString(reason) {
			return "", &Error{Message: "Google authorization failed: " + reason}
		}
		return "", &Error{Message: "Google authorization failed"}
	}
	code := query.Get("code")
	if code == "" {
		return "", &Error{Message: "authorization response contains no code"}
	}
	redact.Register(code)
	return code, nil
}

// parseRedirect validates a pasted redirect URL. Only the exact loopback
// address this login is listening on is accepted.
func parseRedirect(raw, redirectURL, state string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	want, _ := url.Parse(redirectURL)
	if err != nil || want == nil || u.Scheme != "http" || u.Host != want.Host || u.Path != callbackPath || u.User != nil {
		return "", &Error{Message: "pasted text is not the redirect URL of this login (expected " + redirectURL + "?code=...&state=...)"}
	}
	return parseCallback(u.Query(), state)
}

// storeProber is implemented by stores that can tell, before a login starts,
// whether they will be able to save its result.
type storeProber interface{ Probe() error }

func loginLoopback(ctx context.Context, config *oauth2.Config, options LoginOptions) error {
	if options.Store == nil {
		options.Store = KeyringStore{}
	}
	if options.Output == nil {
		options.Output = io.Discard
	}
	if options.Input == nil {
		options.Input = os.Stdin
	}
	if probe, ok := options.Store.(storeProber); ok {
		if err := probe.Probe(); err != nil {
			return err
		}
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("open OAuth loopback listener: %w", err)
	}
	config.RedirectURL = "http://" + listener.Addr().String() + callbackPath
	state := randomState()
	verifier := oauth2.GenerateVerifier()
	redact.Register(verifier)
	authURL := config.AuthCodeURL(state, oauth2.AccessTypeOffline, oauth2.S256ChallengeOption(verifier), oauth2.SetAuthURLParam("prompt", "consent"))

	results := make(chan callbackResult, 2)
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+callbackPath, func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if subtle.ConstantTimeCompare([]byte(query.Get("state")), []byte(state)) != 1 {
			http.Error(w, "Invalid OAuth state.", http.StatusBadRequest)
			return
		}
		code, err := parseCallback(query, state)
		select {
		case results <- callbackResult{code: code, err: err}:
		default:
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "Authorization response received. You can close this window.\n")
	})
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	serverDone := make(chan error, 1)
	go func() { serverDone <- server.Serve(listener) }()
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			_ = server.Close()
		}
		<-serverDone
	}()

	if _, err := fmt.Fprintf(options.Output, "Open this URL and sign in with your personal Google Account:\n%s\n", authURL); err != nil {
		return err
	}
	acceptPaste := options.NoBrowser
	if !options.NoBrowser {
		if err := openBrowser(ctx, authURL); err != nil {
			acceptPaste = true
			if _, writeErr := fmt.Fprintln(options.Output, "Could not open a browser. Open the URL above manually."); writeErr != nil {
				return writeErr
			}
		}
	}
	if acceptPaste {
		if _, err := fmt.Fprintf(options.Output, "If your browser runs on another machine, the final page will fail to load.\nCopy the full URL from its address bar (%s?code=...&state=...) and paste it here:\n", config.RedirectURL); err != nil {
			return err
		}
		// Closing a closable input on cancellation releases a blocking terminal or pipe read.
		stop := context.AfterFunc(ctx, func() {
			if closer, ok := options.Input.(io.Closer); ok {
				_ = closer.Close()
			}
		})
		defer stop()
		go func() {
			line, _ := bufio.NewReader(io.LimitReader(options.Input, maxPasteBytes)).ReadString('\n')
			if strings.TrimSpace(line) == "" {
				return // EOF or an empty line: keep waiting for the loopback callback.
			}
			code, err := parseRedirect(line, config.RedirectURL, state)
			select {
			case results <- callbackResult{code: code, err: err}:
			default:
			}
		}()
	}

	select {
	case <-ctx.Done():
		return ctx.Err()
	case response := <-results:
		if response.err != nil {
			return response.err
		}
		token, err := config.Exchange(ctx, response.code, oauth2.VerifierOption(verifier))
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return &Error{Message: "OAuth code exchange failed; check your desktop client and try auth login again"}
		}
		redact.Register(token.AccessToken)
		redact.Register(token.RefreshToken)
		return options.Store.Save(&Saved{Token: token, ClientID: config.ClientID, ClientSecret: config.ClientSecret,
			Scopes: append([]string(nil), config.Scopes...), Project: options.Project})
	}
}

func randomState() string {
	value := make([]byte, 32)
	_, _ = rand.Read(value) // crypto/rand.Read is guaranteed to fill the buffer in Go 1.26.
	return base64.RawURLEncoding.EncodeToString(value)
}

func openBrowser(ctx context.Context, target string) error {
	var command *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		command = exec.CommandContext(ctx, "rundll32", "url.dll,FileProtocolHandler", target)
	case "darwin":
		command = exec.CommandContext(ctx, "open", target)
	case "linux":
		command = exec.CommandContext(ctx, "xdg-open", target)
	default:
		return errors.New("no browser launcher for this platform")
	}
	return command.Run()
}
