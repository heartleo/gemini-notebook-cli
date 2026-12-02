package cli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/heartleo/gemini-notebook-cli/internal/auth"
	"github.com/heartleo/gemini-notebook-cli/internal/config"
	"github.com/heartleo/gemini-notebook-cli/notebook"
)

func (a *app) authCommand() *cobra.Command {
	group := &cobra.Command{Use: "auth", Short: "Manage OS-keyring OAuth, print tokens, or inspect credential resolution"}
	var loginOptions auth.LoginOptions
	var timeout time.Duration
	login := &cobra.Command{Use: "login", Short: "Sign in through Google OAuth using a browser, PKCE, and a loopback redirect", Args: exactArgs(0),
		Long: "Sign in with your personal Google Account. The OAuth client is the --client-secret file, " + auth.ClientSecretFileEnv +
			", the configured clientSecretFile, or the client embedded in a release build, in that order.\n" +
			"On a remote shell (SSH), use --no-browser: open the printed URL on your own machine, approve access, then paste the full\n" +
			"http://127.0.0.1:PORT/oauth/callback?... URL that the browser fails to load back into this terminal.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if a.options.noInteractive {
				return invalid("interactive login is disabled; provide a token or configure ADC")
			}
			if a.options.dryRun {
				return invalid("auth login is interactive; --dry-run applies to REST commands")
			}
			if timeout <= 0 {
				return invalid("login-timeout must be positive")
			}
			if loginOptions.ClientSecretPath == "" {
				loginOptions.ClientSecretPath = a.settings[settingClientSecretFile].Value
			}
			loginOptions.Store, loginOptions.Output, loginOptions.Project, loginOptions.Input = a.runtime.Store, a.runtime.Err, a.options.project, a.runtime.In
			ctx, cancel := context.WithTimeout(cmd.Context(), timeout)
			defer cancel()
			if err := auth.Login(ctx, loginOptions); err != nil {
				return err
			}
			return a.print(map[string]string{"status": "authenticated", "credentialSource": "oauth", "storage": "os-keyring"})
		}}
	login.Flags().StringVar(&loginOptions.ClientSecretPath, "client-secret", "", "Google OAuth Desktop app client JSON (env "+auth.ClientSecretFileEnv+")")
	login.Flags().BoolVar(&loginOptions.Readonly, "readonly", false, "Request notebook.readonly instead of notebook write access")
	login.Flags().BoolVar(&loginOptions.NoBrowser, "no-browser", false, "Print the authorization URL without launching a browser and accept the pasted redirect URL")
	login.Flags().DurationVar(&timeout, "login-timeout", 5*time.Minute, "Maximum time for browser authorization")
	logout := &cobra.Command{Use: "logout", Short: "Remove only this CLI's stored OAuth credentials", Args: exactArgs(0), RunE: func(_ *cobra.Command, _ []string) error {
		if a.options.dryRun {
			return invalid("auth logout does not support --dry-run")
		}
		if err := a.runtime.Store.Delete(); err != nil {
			return err
		}
		return a.print(map[string]string{"status": "logged_out", "removed": "gemini-notebook-cli OAuth credentials"})
	}}
	group.AddCommand(login, a.authStatusCommand("status"), a.printAccessTokenCommand(), logout)
	return group
}

// printAccessTokenCommand bridges this CLI's credentials to tools that need a
// bearer token, such as Google's hosted Notebook MCP server. It prints the live
// token on purpose and is therefore the only command that bypasses redaction.
func (a *app) printAccessTokenCommand() *cobra.Command {
	var format string
	command := &cobra.Command{Use: "print-access-token", Short: "Print a fresh access token for the selected credentials (for MCP clients and curl)", Args: exactArgs(0),
		Long: "Print an access token, refreshing it first when needed. Formats:\n" +
			"  raw      the token only (default)\n" +
			"  json     token, type, expiry, and quota project\n" +
			"  headers  a JSON object with the Authorization header, plus x-goog-user-project when a project is selected (required with ADC), for https://notebook.googleapis.com/mcp\n" +
			"Access tokens last about one hour. Treat the output as a secret.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if a.options.dryRun {
				return invalid("--dry-run never loads credentials, so print-access-token does not support it")
			}
			switch format {
			case "raw", "json", "headers":
			default:
				return invalid("format must be raw, json, or headers")
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), a.options.timeout)
			defer cancel()
			credentials, err := a.runtime.Resolve(ctx, auth.Options{Mode: a.options.authMode, AccessToken: a.accessToken(), Project: a.options.project, Store: a.runtime.Store})
			if err != nil {
				return err
			}
			token, err := credentials.TokenSource.Token()
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if _, ok := errors.AsType[*auth.Error](err); ok {
					return err
				}
				return &auth.Error{Message: "could not obtain an access token from the selected credentials"}
			}
			if format == "headers" && credentials.Project == "" && credentials.Kind == "adc" {
				return invalid("a quota project is required for MCP headers with ADC; use --project, GEMINI_NOTEBOOK_PROJECT, or config set project")
			}
			var value any
			switch format {
			case "json":
				result := map[string]any{"accessToken": token.AccessToken, "tokenType": "Bearer", "project": credentials.Project}
				if !token.Expiry.IsZero() {
					result["expiry"] = token.Expiry.UTC().Format(time.RFC3339)
				}
				value = result
			case "headers":
				headers := map[string]string{"Authorization": "Bearer " + token.AccessToken}
				if credentials.Project != "" {
					headers["x-goog-user-project"] = credentials.Project
				}
				value = headers
			default:
				_, err := fmt.Fprintln(a.runtime.Out, token.AccessToken)
				return err
			}
			return a.encode(value)
		}}
	command.Flags().StringVar(&format, "format", "raw", "Output format: raw, json, or headers")
	return command
}

func (a *app) authStatusCommand(name string) *cobra.Command {
	var check, requireWrite bool
	command := &cobra.Command{Use: name, Short: "Inspect credential source; optionally verify identity, scopes, and API access", Args: exactArgs(0), RunE: func(cmd *cobra.Command, _ []string) error {
		if a.options.dryRun {
			return invalid("--dry-run applies to REST commands")
		}
		if requireWrite && !check {
			return invalid("--require-write needs --check")
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), a.options.timeout)
		defer cancel()
		credentials, err := a.runtime.Resolve(ctx, auth.Options{Mode: a.options.authMode, AccessToken: a.accessToken(), Project: a.options.project, Store: a.runtime.Store})
		if err != nil {
			return err
		}
		origin := credentials.Kind
		switch credentials.Kind {
		case "oauth":
			origin = "keyring"
		case "token":
			origin = a.settings[settingAccessToken].Source
		}
		// A project that no flag, environment variable, or config supplied came with the credentials.
		project := settingValue{Value: credentials.Project, Source: a.settings[settingProject].Source}
		if project.Source == "unset" && credentials.Project != "" {
			project.Source = origin
		}
		settings := maps.Clone(a.settings)
		settings[settingProject] = project
		result := map[string]any{"credentialSource": credentials.Kind, "credentialOrigin": origin, "project": credentials.Project, "projectOrigin": project.Source,
			"configPath": a.options.configPath, "endpoint": a.options.endpoint, "defaultNotebook": a.options.notebook, "settings": settings,
			"releaseClientEmbedded": auth.ReleaseClientConfigured(), "declaredScopes": credentials.Scopes, "apiReadChecked": false, "writeOperationChecked": false, "tokenInspected": false}
		if check {
			info, err := a.runtime.Inspect(ctx, credentials.TokenSource)
			if err != nil {
				return err
			}
			if !info.NotebookRead {
				return &auth.Error{Message: "access token lacks notebook or notebook.readonly scope; run auth login with Notebook permissions"}
			}
			if requireWrite && !info.NotebookWrite {
				return &auth.Error{Message: "access token is read-only; run auth login without --readonly"}
			}
			result["tokenInfo"], result["tokenInspected"] = info, true
			client, err := a.clientWithCredentials(credentials)
			if err != nil {
				return err
			}
			if _, err := client.ListNotebooks(ctx, notebook.ListOptions{PageSize: 1}); err != nil {
				return err
			}
			result["apiReadChecked"] = true
		}
		return a.print(result)
	}}
	command.Flags().BoolVar(&check, "check", false, "Refresh and inspect the token, then perform a read-only Notebook API request")
	command.Flags().BoolVar(&requireWrite, "require-write", false, "Require the notebook write OAuth scope (does not perform a write)")
	return command
}

func (a *app) configCommand() *cobra.Command {
	group := &cobra.Command{Use: "config", Short: "Read or set non-secret defaults: project, notebook, client-secret-file"}
	get := &cobra.Command{Use: "get", Short: "Show stored defaults and configuration location", Args: exactArgs(0), RunE: func(_ *cobra.Command, _ []string) error {
		return a.print(map[string]any{"path": a.options.configPath, "config": a.config})
	}}
	set := &cobra.Command{Use: "set KEY VALUE", Short: "Set project, notebook, or client-secret-file", Args: exactArgs(2), RunE: func(_ *cobra.Command, args []string) error {
		if a.options.dryRun {
			return invalid("config set does not support --dry-run")
		}
		switch args[0] {
		case "project":
			if args[1] == "" {
				return invalid("project cannot be empty")
			}
			a.config.Project = args[1]
		case "notebook":
			name, err := notebook.NormalizeNotebook(args[1])
			if err != nil {
				return err
			}
			a.config.Notebook = name
		case "client-secret-file":
			if args[1] == "" {
				return invalid("client-secret-file cannot be empty")
			}
			// Only the path is stored; the client JSON itself is never copied into configuration.
			path, err := filepath.Abs(args[1])
			if err != nil {
				return invalid("client-secret-file is not a valid path")
			}
			a.config.ClientSecretFile = path
		default:
			return invalid("configuration key must be project, notebook, or client-secret-file")
		}
		if err := config.Save(a.options.configPath, a.config); err != nil {
			return err
		}
		return a.print(a.config)
	}}
	group.AddCommand(get, set)
	return group
}

func completionCommand() *cobra.Command {
	return &cobra.Command{Use: "completion SHELL", Short: "Generate completion for bash, zsh, fish, or powershell", Args: exactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		switch args[0] {
		case "bash":
			return cmd.Root().GenBashCompletionV2(cmd.OutOrStdout(), true)
		case "zsh":
			return cmd.Root().GenZshCompletion(cmd.OutOrStdout())
		case "fish":
			return cmd.Root().GenFishCompletion(cmd.OutOrStdout(), true)
		case "powershell":
			return cmd.Root().GenPowerShellCompletionWithDesc(cmd.OutOrStdout())
		default:
			return invalid("shell must be bash, zsh, fish, or powershell")
		}
	}}
}
