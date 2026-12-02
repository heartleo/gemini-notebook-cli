// Package cli implements commands and renders errors once at the process boundary.
package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	"github.com/spf13/cobra"
	"golang.org/x/oauth2"

	"github.com/heartleo/gemini-notebook-cli/internal/auth"
	"github.com/heartleo/gemini-notebook-cli/internal/config"
	"github.com/heartleo/gemini-notebook-cli/internal/redact"
	"github.com/heartleo/gemini-notebook-cli/notebook"
)

// Setting names reported by whoami and auth status.
const (
	settingProject          = "project"
	settingNotebook         = "notebook"
	settingEndpoint         = "endpoint"
	settingAuth             = "auth"
	settingConfig           = "config"
	settingClientSecretFile = "clientSecretFile"
	settingAccessToken      = "accessToken"
)

// settingValue records a resolved setting and where it came from: flag, env,
// config, default, or unset. Credential-store and ADC origins are added by the
// credential resolver. Access tokens are reported as set/unset, never by value.
type settingValue struct {
	Value  string `json:"value"`
	Source string `json:"source"`
}

// pick applies the precedence flag > environment > stored configuration > default.
func pick(changed bool, flagValue, envValue, storedValue, defaultValue string) settingValue {
	switch {
	case changed && flagValue != "":
		return settingValue{Value: flagValue, Source: "flag"}
	case envValue != "":
		return settingValue{Value: envValue, Source: "env"}
	case storedValue != "":
		return settingValue{Value: storedValue, Source: "config"}
	case defaultValue != "":
		return settingValue{Value: defaultValue, Source: "default"}
	}
	return settingValue{Source: "unset"}
}

// Runtime supplies process dependencies; tests do not modify global streams or environment.
type Runtime struct {
	In      io.Reader
	Out     io.Writer
	Err     io.Writer
	Env     func(string) string
	Store   auth.Store
	Resolve func(context.Context, auth.Options) (auth.Credentials, error)
	Version string
	Inspect func(context.Context, oauth2.TokenSource) (auth.TokenInfo, error)
}

type options struct {
	project       string
	notebook      string
	endpoint      string
	authMode      string
	output        string
	configPath    string
	timeout       time.Duration
	retries       int
	dryRun        bool
	accessToken   string
	noInteractive bool
}

type app struct {
	runtime  Runtime
	options  options
	config   config.Config
	settings map[string]settingValue
}

func NewRoot(runtime Runtime) *cobra.Command {
	if runtime.In == nil {
		runtime.In = os.Stdin
	}
	if runtime.Out == nil {
		runtime.Out = os.Stdout
	}
	if runtime.Err == nil {
		runtime.Err = os.Stderr
	}
	if runtime.Env == nil {
		runtime.Env = os.Getenv
	}
	if runtime.Store == nil {
		runtime.Store = auth.KeyringStore{}
	}
	if runtime.Resolve == nil {
		runtime.Resolve = auth.Resolve
	}
	if runtime.Version == "" {
		runtime.Version = "dev"
	}
	if runtime.Inspect == nil {
		runtime.Inspect = func(ctx context.Context, source oauth2.TokenSource) (auth.TokenInfo, error) {
			return auth.Inspect(ctx, source, &http.Client{Timeout: 30 * time.Second})
		}
	}
	a := &app{runtime: runtime}
	root := &cobra.Command{Use: "gemini-notebook-cli", Short: "Manage Gemini Notebook notebooks and sources",
		Long:          "Manage the official Gemini Notebook REST API. JSON results go to stdout; diagnostics go to stderr.\nChat, Deep Research, deletion, and artifact generation are not exposed by this API.",
		SilenceErrors: true, SilenceUsage: true, Version: runtime.Version,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() }}
	root.SetIn(runtime.In)
	root.SetOut(runtime.Out)
	root.SetErr(runtime.Err)
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return &notebook.ValidationError{Message: err.Error()} })
	flags := root.PersistentFlags()
	flags.StringVar(&a.options.project, "project", "", "Google Cloud quota project ID (env GEMINI_NOTEBOOK_PROJECT)")
	flags.StringVar(&a.options.notebook, "notebook", "", "Default notebook ID or resource name (env GEMINI_NOTEBOOK_NOTEBOOK)")
	flags.StringVar(&a.options.endpoint, "endpoint", "", "API origin; HTTPS, or loopback HTTP for tests (env GEMINI_NOTEBOOK_ENDPOINT; default "+notebook.DefaultEndpoint+")")
	flags.StringVar(&a.options.authMode, "auth", "auto", "Credential provider: auto, oauth, adc, token")
	flags.StringVar(&a.options.accessToken, "access-token", "", "Explicit OAuth token; overrides GEMINI_NOTEBOOK_ACCESS_TOKEN (prefer environment variables)")
	flags.BoolVar(&a.options.noInteractive, "no-interactive", false, "Disable interactive authorization")
	flags.StringVarP(&a.options.output, "output", "o", "json", "Output format: json or text")
	flags.StringVar(&a.options.configPath, "config", "", "Non-secret configuration file (env GEMINI_NOTEBOOK_CONFIG)")
	flags.DurationVar(&a.options.timeout, "timeout", 60*time.Second, "HTTP timeout per request")
	flags.IntVar(&a.options.retries, "retries", 3, "Retry count for transient GET failures (0-10); writes are not retried")
	flags.BoolVar(&a.options.dryRun, "dry-run", false, "Validate and print an API request plan without authentication or network calls")
	root.PersistentPreRunE = func(_ *cobra.Command, _ []string) error {
		changed := flags.Changed
		switch a.options.authMode {
		case "auto", "oauth", "oauth2", "adc", "token":
		default:
			return invalid("auth must be auto, oauth, oauth2, adc, or token")
		}
		if a.options.output != "json" && a.options.output != "text" {
			return invalid("output must be json or text")
		}
		if a.options.timeout <= 0 {
			return invalid("timeout must be positive")
		}
		if a.options.retries < 0 || a.options.retries > 10 {
			return invalid("retries must be between 0 and 10")
		}
		defaultPath := ""
		if a.options.configPath == "" && runtime.Env("GEMINI_NOTEBOOK_CONFIG") == "" {
			path, err := config.DefaultPath()
			if err != nil {
				return err
			}
			defaultPath = path
		}
		configSetting := pick(changed("config"), a.options.configPath, runtime.Env("GEMINI_NOTEBOOK_CONFIG"), "", defaultPath)
		a.options.configPath = configSetting.Value
		value, err := config.Load(a.options.configPath)
		if err != nil {
			return err
		}
		a.config = value
		a.settings = map[string]settingValue{
			settingConfig:           configSetting,
			settingProject:          pick(changed("project"), a.options.project, runtime.Env("GEMINI_NOTEBOOK_PROJECT"), value.Project, ""),
			settingNotebook:         pick(changed("notebook"), a.options.notebook, runtime.Env("GEMINI_NOTEBOOK_NOTEBOOK"), value.Notebook, ""),
			settingEndpoint:         pick(changed("endpoint"), a.options.endpoint, runtime.Env("GEMINI_NOTEBOOK_ENDPOINT"), "", notebook.DefaultEndpoint),
			settingClientSecretFile: pick(false, "", runtime.Env(auth.ClientSecretFileEnv), value.ClientSecretFile, ""),
			settingAuth:             pick(changed("auth"), a.options.authMode, "", "", "auto"),
		}
		token := pick(changed("access-token"), a.options.accessToken, runtime.Env("GEMINI_NOTEBOOK_ACCESS_TOKEN"), "", "")
		a.settings[settingAccessToken] = settingValue{Source: token.Source}
		if token.Value != "" {
			a.settings[settingAccessToken] = settingValue{Value: "[set]", Source: token.Source}
			a.options.accessToken = token.Value
			redact.Register(token.Value)
		}
		a.options.project = a.settings[settingProject].Value
		a.options.notebook = a.settings[settingNotebook].Value
		a.options.endpoint = a.settings[settingEndpoint].Value
		return nil
	}
	root.AddCommand(a.notebooksCommand(), a.sourcesCommand(), a.authCommand(), a.authStatusCommand("whoami"), a.configCommand(), completionCommand())
	return root
}

func fallback(value, other string) string {
	if value != "" {
		return value
	}
	return other
}

func invalid(message string) error { return &notebook.ValidationError{Message: message} }

func exactArgs(count int) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if err := cobra.ExactArgs(count)(cmd, args); err != nil {
			return invalid(err.Error())
		}
		return nil
	}
}

func rangeArgs(minimum, maximum int) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if err := cobra.RangeArgs(minimum, maximum)(cmd, args); err != nil {
			return invalid(err.Error())
		}
		return nil
	}
}

func (a *app) client(ctx context.Context) (*notebook.Client, error) {
	options := notebook.Options{Endpoint: a.options.endpoint, Project: a.options.project,
		MaxRetries: a.options.retries, HTTPClient: &http.Client{Timeout: a.options.timeout}}
	if a.options.dryRun {
		options.DryRun = func(plan notebook.Plan) error { return a.print(plan) }
		return notebook.NewClient(options)
	}
	credentials, err := a.runtime.Resolve(ctx, auth.Options{Mode: a.options.authMode,
		AccessToken: a.accessToken(), Project: a.options.project, Store: a.runtime.Store})
	if err != nil {
		return nil, err
	}
	return a.clientWithCredentials(credentials)
}

func (a *app) accessToken() string {
	return fallback(a.options.accessToken, a.runtime.Env("GEMINI_NOTEBOOK_ACCESS_TOKEN"))
}

func (a *app) clientWithCredentials(credentials auth.Credentials) (*notebook.Client, error) {
	// Google documents x-goog-user-project as required only for Application
	// Default Credentials. Tokens from an OAuth client, and bare tokens, go
	// without it unless a project was selected; the service rejects a request
	// that does need one.
	if credentials.Project == "" && credentials.Kind == "adc" {
		return nil, invalid("a quota project is required with ADC; use --project, GEMINI_NOTEBOOK_PROJECT, or config set project")
	}
	return notebook.NewClient(notebook.Options{Endpoint: a.options.endpoint, Project: credentials.Project, TokenSource: credentials.TokenSource,
		MaxRetries: a.options.retries, HTTPClient: &http.Client{Timeout: a.options.timeout}})
}

func (a *app) result(value any, err error) error {
	if err != nil {
		return err
	}
	if a.options.dryRun {
		return nil
	}
	return a.print(value)
}

// print renders a result and masks any registered credential before it reaches
// stdout. Commands that must emit a credential on purpose write to Out directly.
func (a *app) print(value any) error {
	var rendered bytes.Buffer
	if err := a.render(&rendered, value); err != nil {
		return err
	}
	_, err := io.WriteString(a.runtime.Out, redact.Scrub(rendered.String()))
	return err
}

// encode writes indented JSON to stdout without redaction, for commands whose
// purpose is to emit a credential.
func (a *app) encode(value any) error {
	encoder := json.NewEncoder(a.runtime.Out)
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)
	return encoder.Encode(value)
}

func (a *app) render(out io.Writer, value any) error {
	if a.options.output == "text" {
		w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		switch value := value.(type) {
		case notebook.Notebook:
			_, err := fmt.Fprintf(w, "NAME\tTITLE\tCREATED\n%s\t%s\t%s\n", safeText(value.Name), safeText(value.DisplayName), safeText(value.CreateTime))
			if err != nil {
				return err
			}
			return w.Flush()
		case notebook.Source:
			_, err := fmt.Fprintf(w, "NAME\tSTATE\tTITLE\n%s\t%s\t%s\n", safeText(value.Name), safeText(value.State), safeText(value.DisplayName))
			if err != nil {
				return err
			}
			return w.Flush()
		case notebook.NotebookPage:
			if _, err := fmt.Fprintln(w, "NAME\tTITLE\tCREATED"); err != nil {
				return err
			}
			for _, row := range value.Notebooks {
				if _, err := fmt.Fprintf(w, "%s\t%s\t%s\n", safeText(row.Name), safeText(row.DisplayName), safeText(row.CreateTime)); err != nil {
					return err
				}
			}
			if value.NextPageToken != "" {
				if _, err := fmt.Fprintf(w, "NEXT_PAGE_TOKEN\t%s\n", safeText(value.NextPageToken)); err != nil {
					return err
				}
			}
			return w.Flush()
		case notebook.SourcePage:
			if _, err := fmt.Fprintln(w, "NAME\tSTATE\tTITLE"); err != nil {
				return err
			}
			for _, row := range value.Sources {
				if _, err := fmt.Fprintf(w, "%s\t%s\t%s\n", safeText(row.Name), safeText(row.State), safeText(row.DisplayName)); err != nil {
					return err
				}
			}
			if value.NextPageToken != "" {
				if _, err := fmt.Fprintf(w, "NEXT_PAGE_TOKEN\t%s\n", safeText(value.NextPageToken)); err != nil {
					return err
				}
			}
			return w.Flush()
		}
	}
	return encodeJSON(out, value)
}

// isTerminalControl reports characters that a terminal may act on or that can
// disguise text: C0 and C1 controls, DEL, line and paragraph separators, and
// the bidirectional embedding, override, and isolate controls.
func isTerminalControl(r rune) bool {
	return unicode.IsControl(r) || r == ' ' || r == ' ' ||
		(r >= '‪' && r <= '‮') || (r >= '⁦' && r <= '⁩')
}

// safeText replaces terminal control characters in text that came from the
// service with spaces, so a response cannot move the cursor, change colors, or
// forge a line in table output or a text-mode error.
func safeText(value string) string {
	return strings.Map(func(r rune) rune {
		if isTerminalControl(r) {
			return ' '
		}
		return r
	}, value)
}

// escapeJSONControls rewrites the characters that Go's JSON encoder leaves raw
// but a terminal may act on (C1 controls and bidirectional overrides) as \uXXXX
// escapes. In valid JSON they occur only inside strings, where the escape means
// the same thing.
func escapeJSONControls(encoded []byte) []byte {
	var out bytes.Buffer
	for _, r := range string(encoded) {
		if r >= 0x80 && isTerminalControl(r) {
			fmt.Fprintf(&out, `\u%04x`, r)
			continue
		}
		out.WriteRune(r)
	}
	return out.Bytes()
}

// writeJSONLine writes value as one compact JSON line with terminal controls escaped.
func writeJSONLine(out io.Writer, value any) error {
	var encoded bytes.Buffer
	if err := json.NewEncoder(&encoded).Encode(value); err != nil {
		return err
	}
	_, err := out.Write(escapeJSONControls(encoded.Bytes()))
	return err
}

// encodeJSON indents value as JSON with terminal controls escaped.
func encodeJSON(out io.Writer, value any) error {
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return err
	}
	_, err := out.Write(escapeJSONControls(encoded.Bytes()))
	return err
}

// Execute returns a process exit code, leaving os.Exit exclusively to main.
func Execute(ctx context.Context, args []string, runtime Runtime) int {
	root := NewRoot(runtime)
	root.SetArgs(args)
	_, err := root.ExecuteContextC(ctx)
	if err == nil {
		return 0
	}
	code := ExitCode(err)
	format, _ := root.PersistentFlags().GetString("output")
	if format == "json" {
		payload := map[string]any{"message": err.Error(), "exitCode": code}
		if apiErr, ok := errors.AsType[*notebook.APIError](err); ok {
			payload["api"] = apiErr
			payload["hint"] = apiHint(apiErr)
		}
		if processing, ok := errors.AsType[*notebook.ProcessingError](err); ok {
			payload["source"] = processing.Source
		}
		var rendered bytes.Buffer
		if json.NewEncoder(&rendered).Encode(map[string]any{"error": payload}) == nil {
			_, _ = io.WriteString(root.ErrOrStderr(), redact.Scrub(string(escapeJSONControls(rendered.Bytes()))))
		}
	} else {
		_, _ = fmt.Fprintln(root.ErrOrStderr(), "Error:", safeText(redact.Scrub(err.Error())))
	}
	return code
}

func ExitCode(err error) int {
	if errors.Is(err, context.Canceled) {
		return 130
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return 124
	}
	if _, ok := errors.AsType[*notebook.ValidationError](err); ok {
		return 2
	}
	if _, ok := errors.AsType[*auth.Error](err); ok {
		return 3
	}
	if _, ok := errors.AsType[*notebook.CredentialsError](err); ok {
		return 3
	}
	if _, ok := errors.AsType[*notebook.ProcessingError](err); ok {
		return 6
	}
	if apiErr, ok := errors.AsType[*notebook.APIError](err); ok {
		switch apiErr.HTTPStatus {
		case 401, 403:
			return 3
		case 404:
			return 4
		case 429:
			return 5
		}
	}
	if strings.HasPrefix(err.Error(), "unknown command") || strings.HasPrefix(err.Error(), "required flag") || strings.HasPrefix(err.Error(), "at least one of the flags") || strings.HasPrefix(err.Error(), "if any flags in the group") {
		return 2
	}
	return 1
}
