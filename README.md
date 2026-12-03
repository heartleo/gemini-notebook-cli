<div align="center">

<h1>gemini-notebook-cli</h1>

A CLI for the [Gemini Notebook](https://notebook.google.com) API.

<p>
  <a href="go.mod"><img src="https://img.shields.io/github/go-mod/go-version/heartleo/gemini-notebook-cli" alt="Go version" height="20"/></a>
  <a href="https://github.com/heartleo/gemini-notebook-cli/actions/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/heartleo/gemini-notebook-cli/ci.yml" alt="CI" height="20"/></a>
  <a href="https://github.com/heartleo/gemini-notebook-cli/releases"><img src="https://img.shields.io/github/v/release/heartleo/gemini-notebook-cli?include_prereleases" alt="Release" height="20"/></a>
  <a href="https://github.com/heartleo/gemini-notebook-cli/releases"><img src="https://img.shields.io/github/downloads/heartleo/gemini-notebook-cli/total" alt="Downloads" height="20"/></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-green" alt="License" height="20"/></a>
</p>

[Install](#install) · [Quick start](#quick-start) · [Commands](#commands) · [MCP server](#mcp-server) · [Docs](#documentation)

</div>

> [!IMPORTANT]
> The Gemini Notebook API is in Public Preview for personal Google Accounts only.
> Commands and output may change with Google's [roadmap](https://developers.google.com/notebook/docs/roadmap).

## Features

- **Notebooks** — create, list, get, and rename
- **Sources** — web pages, captioned YouTube, and text/Markdown
- **Uploads** — files up to 200 MiB (PDF, DOCX, PPTX, audio, images, etc.)
- **Auth** — OAuth (OS keyring), ADC, or access token
- **Automation** — JSON/table output, offline `--dry-run`, exit codes
- **MCP** — token helper for Google's [Notebook MCP server](https://developers.google.com/notebook/docs/mcp)

## Install

**macOS / Linux:**

```sh
curl -fsSL https://raw.githubusercontent.com/heartleo/gemini-notebook-cli/main/scripts/install.sh | sh
```

**Windows (PowerShell):**

```powershell
irm https://raw.githubusercontent.com/heartleo/gemini-notebook-cli/main/scripts/install.ps1 | iex
```

**Go (1.26.11+):**

```sh
go install github.com/heartleo/gemini-notebook-cli/cmd/gemini-notebook-cli@latest
```

- Install scripts verify `SHA256SUMS.txt`.
- Override version or path with `GEMINI_NOTEBOOK_CLI_VERSION` / `GEMINI_NOTEBOOK_CLI_INSTALL_DIR`.

## Quick start

Sign in to [Gemini Notebook](https://notebook.google.com) once with a personal Google Account,
then create a Desktop OAuth client ([guide](https://developers.google.com/notebook/docs/authentication)):

1. [Enable `notebook.googleapis.com`](https://console.cloud.google.com/apis/library/notebook.googleapis.com)
   in a Google Cloud project ([create one](https://cloud.google.com/resource-manager/docs/creating-managing-projects)).
2. Configure [Branding](https://console.cloud.google.com/auth/branding) and add `https://www.googleapis.com/auth/notebook`
   under [Data Access](https://console.cloud.google.com/auth/scopes).
3. If the app is in **Testing**, add your account under **Audience → Test users**.
4. Under [Clients](https://console.cloud.google.com/auth/clients), create a **Desktop app** client (not Web)
   and save its JSON outside any repo.

Sign in (opens your browser) and create a notebook:

```sh
gemini-notebook-cli auth login --client-secret /path/to/client_secret.json
gemini-notebook-cli notebooks create --title "My first notebook"
```

Take `NOTEBOOK_ID` from the returned `name` (`notebooks/NOTEBOOK_ID`) to add a source:

```sh
gemini-notebook-cli sources add NOTEBOOK_ID --text "Some research notes" --wait
```

Tips:

- Save the client path: `gemini-notebook-cli config set client-secret-file /path/to/client_secret.json`
- SSH (`--no-browser`), ADC, or tokens: see [Authentication](docs/authentication.md)
- Sign-in errors: see [Troubleshooting](docs/authentication-troubleshooting.md)

## Commands

Run `gemini-notebook-cli config set notebook NOTEBOOK_ID` to omit `NOTEBOOK_ID` below.

| Task | Command |
| --- | --- |
| Create notebook | `gemini-notebook-cli notebooks create --title "Research"` |
| List notebooks | `gemini-notebook-cli notebooks list --all` |
| Rename notebook | `gemini-notebook-cli notebooks rename NOTEBOOK_ID --title "New title"` |
| Add URL / YouTube | `gemini-notebook-cli sources add NOTEBOOK_ID --url https://example.com --wait` |
| Add text | `gemini-notebook-cli sources add NOTEBOOK_ID --text "Research notes"` |
| Add Markdown file | `gemini-notebook-cli sources add NOTEBOOK_ID --text-file notes.md --wait` |
| Upload file | `gemini-notebook-cli sources upload NOTEBOOK_ID paper.pdf --wait` |
| List sources | `gemini-notebook-cli sources list NOTEBOOK_ID --all` |
| Dry run | `gemini-notebook-cli sources add NOTEBOOK_ID --text "hello" --dry-run` |

Pass `--output text` for tables, or `--help` on any command for flags.

## MCP server

Register Google's [Notebook MCP server](https://developers.google.com/notebook/docs/mcp) in Claude Code
with automatic token refresh:

```sh
claude mcp add-json --scope user gemini-notebook-api '{
  "type": "http",
  "url": "https://notebook.googleapis.com/mcp",
  "headersHelper": "gemini-notebook-cli auth print-access-token --format headers"
}'
```

Requires `gemini-notebook-cli` signed in and on `PATH`.
See [MCP server](docs/mcp.md) for ADC, other clients, and limits.

## Documentation

| Guide | Covers |
| --- | --- |
| [Usage](docs/usage.md) | Notebooks, sources, uploads, output, configuration, exit codes |
| [Authentication](docs/authentication.md) | OAuth login, ADC, access tokens, credential storage |
| [MCP server](docs/mcp.md) | Tokens and headers for Google's Notebook MCP server |
| [Troubleshooting](docs/authentication-troubleshooting.md) | Client setup, "This app is blocked", and common API errors |

Report bugs in [Issues](https://github.com/heartleo/gemini-notebook-cli/issues) with
`gemini-notebook-cli --version`, your OS, command, and error (redact tokens/secrets).
