<div align="center">

<h1>gemini-notebook-cli</h1>

A command-line client for the Gemini Notebook API (Public Preview).

[Install](#install) · [Quick start](#quick-start) · [Commands](#commands) · [MCP server setup](#mcp-server-setup) · [Docs](#documentation)

</div>

> [!IMPORTANT]
> The Gemini Notebook API is in an Early Access Public Preview and under active development. During the preview it works only with personal Google Accounts, and Google's [roadmap](https://developers.google.com/notebook/docs/roadmap) is subject to change. This CLI offers the methods the API exposes today, so its commands and output can change as the API does.

gemini-notebook-cli manages notebooks and sources in [Gemini Notebook](https://notebook.google.com) from a terminal or a script. Results are JSON by default. OAuth tokens stay in your operating system's credential store, and the only file the CLI writes is a small `config.json` of non-secret defaults.

## Features

- Create, list, get, and rename notebooks
- Add web pages, captioned YouTube videos, and text as sources, then wait for ingestion
- Upload files up to 200 MiB, such as PDF, DOCX, PPTX, EPUB, CSV, text, audio, and images
- Sign in with OAuth, Application Default Credentials, or an access token
- Preview any write as a dry run that needs no login
- Return JSON or tables, with exit codes for scripts
- Supply access tokens to Google's hosted [Notebook MCP server](https://developers.google.com/notebook/docs/mcp)

Chat, Deep Research, deletion, source-text retrieval, and artifact generation are not available, because the API does not offer them in the preview.

## Install

macOS and Linux:

```sh
curl -fsSL https://raw.githubusercontent.com/heartleo/gemini-notebook-cli/main/scripts/install.sh | sh
```

Windows (PowerShell):

```powershell
irm https://raw.githubusercontent.com/heartleo/gemini-notebook-cli/main/scripts/install.ps1 | iex
```

The scripts install the latest release into `~/.local/bin` (Windows: `%LOCALAPPDATA%\Programs\gemini-notebook-cli`) after checking the download against the release's `SHA256SUMS.txt`. Set `GEMINI_NOTEBOOK_CLI_VERSION`, for example to `v0.1.0`, to pick a release, and `GEMINI_NOTEBOOK_CLI_INSTALL_DIR` to pick the directory.

With Go 1.26.11 or later (with automatic toolchain selection enabled, Go downloads the required toolchain for this module):

```sh
go install github.com/heartleo/gemini-notebook-cli/cmd/gemini-notebook-cli@latest
gemini-notebook-cli --help
```

To build from a checkout, run this in the module directory. On Windows, use `-o gemini-notebook-cli.exe`.

```sh
go build -trimpath -o gemini-notebook-cli ./cmd/gemini-notebook-cli
```

## Quick start

You need a personal Google account that has opened [Gemini Notebook](https://notebook.google.com) at least once, and a Desktop OAuth client file. Create the client once, following Google's [Notebook authentication guide](https://developers.google.com/notebook/docs/authentication):

1. In a Google Cloud project ([create one](https://cloud.google.com/resource-manager/docs/creating-managing-projects) if you have none), [enable the Gemini Notebook API](https://console.cloud.google.com/apis/library/notebook.googleapis.com) (`notebook.googleapis.com`).
2. On the [Branding](https://console.cloud.google.com/auth/branding) page, fill in the app details. On the [Data Access](https://console.cloud.google.com/auth/scopes) page, add the `https://www.googleapis.com/auth/notebook` scope. If the app's publishing status is Testing, also add your own account under Audience / Test users.
3. On the [Clients](https://console.cloud.google.com/auth/clients) page, create a Desktop app client ([OAuth 2.0 for desktop apps](https://developers.google.com/identity/protocols/oauth2/native-app)) and download its JSON, outside any repository. A Web application client does not work with `auth login`.

Then sign in and make your first notebook. Replace the path with your downloaded file; `auth login` opens your browser:

```sh
gemini-notebook-cli auth login --client-secret /path/to/client_secret.json
gemini-notebook-cli notebooks create --title "My first notebook"
```

The output is JSON. Its `name` field is `notebooks/NOTEBOOK_ID`. Replace `NOTEBOOK_ID` with that ID to add a text source and wait until it is `ACTIVE`:

```sh
gemini-notebook-cli sources add NOTEBOOK_ID --text "Some research notes" --wait
```

Add `--output text` to any list command for tables. Login is saved in your credential store, so later commands need no sign-in. If a step fails, see [Troubleshooting](docs/authentication-troubleshooting.md).

These settings are optional:

| To do this | Use |
| --- | --- |
| Stop passing the client file | `gemini-notebook-cli config set client-secret-file /path/to/client_secret.json`, then run `auth login` alone |
| Skip the notebook ID on every command | `gemini-notebook-cli config set notebook NOTEBOOK_ID` |
| Check the login and the write scope | `gemini-notebook-cli whoami --check --require-write` |
| Sign in over SSH or without a local browser | `gemini-notebook-cli auth login --no-browser` |
| Preview a write without signing in | add `--dry-run` to any command that calls the API |
| Use `gcloud` credentials or a token minted elsewhere | see [Authentication](docs/authentication.md), Google's [Notebook quickstart](https://developers.google.com/notebook/docs/quickstart), and [Application Default Credentials](https://cloud.google.com/docs/authentication/application-default-credentials) |

A quota project is optional with `auth login` credentials and required with Application Default Credentials. See [Authentication](docs/authentication.md#authentication).

## Commands

Replace `NOTEBOOK_ID` with an ID from `notebooks list`, or set a default notebook and leave it out.

| Task | Command |
| --- | --- |
| Create a notebook | `gemini-notebook-cli notebooks create --title "Research"` |
| List notebooks | `gemini-notebook-cli notebooks list --all` |
| Rename a notebook | `gemini-notebook-cli notebooks rename NOTEBOOK_ID --title "New title"` |
| Add a web page | `gemini-notebook-cli sources add NOTEBOOK_ID --url https://example.org/page --wait` |
| Add a YouTube video | `gemini-notebook-cli sources add NOTEBOOK_ID --url "https://www.youtube.com/watch?v=VIDEO_ID" --wait` |
| Add text | `gemini-notebook-cli sources add NOTEBOOK_ID --text "Research notes"` |
| Add a Markdown file | `gemini-notebook-cli sources add NOTEBOOK_ID --text-file notes.md --wait` |
| Upload a file | `gemini-notebook-cli sources upload NOTEBOOK_ID paper.pdf --wait` |
| List sources | `gemini-notebook-cli sources list NOTEBOOK_ID --all` |
| Preview a request | `gemini-notebook-cli sources add NOTEBOOK_ID --text "hello" --dry-run` |

Run `gemini-notebook-cli <command> --help` for flags. [Usage](docs/usage.md) covers sources, uploads, output formats, configuration, and exit codes.

## MCP server setup

Google hosts a [Notebook MCP server](https://developers.google.com/notebook/docs/mcp) that is also in preview. `gemini-notebook-cli auth print-access-token --format headers` prints the headers it needs. With Claude Code, register the server so the token is refreshed on every connection:

```sh
claude mcp add-json --scope user gemini-notebook-api '{
  "type": "http",
  "url": "https://notebook.googleapis.com/mcp",
  "headersHelper": "gemini-notebook-cli auth print-access-token --format headers"
}'
```

`gemini-notebook-cli` must be on `PATH` and signed in. See [MCP server](docs/mcp.md) for ADC, other clients, and limits.

## Documentation

| Guide | Covers |
| --- | --- |
| [Usage](docs/usage.md) | Notebooks, sources, uploads, output, configuration, exit codes |
| [Authentication](docs/authentication.md) | OAuth login, Application Default Credentials, access tokens, credential storage |
| [MCP server](docs/mcp.md) | Tokens and headers for Google's Notebook MCP server |
| [Troubleshooting](docs/authentication-troubleshooting.md) | Creating a client, "This app is blocked", and common API errors |

Report bugs in [Issues](https://github.com/heartleo/gemini-notebook-cli/issues) with the output of `gemini-notebook-cli --version`, your OS, the command, and the error. Remove access tokens, authorization codes, and client secrets from anything you paste.
