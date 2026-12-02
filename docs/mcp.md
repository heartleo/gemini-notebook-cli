# Notebook MCP server

Google hosts an MCP server at `https://notebook.googleapis.com/mcp` (Streamable HTTP). Like the REST API, it is in an early access Public Preview. It exposes `create_notebook`, `get_notebook`, `list_notebooks`, `update_notebook`, `create_source`, `get_source`, and `list_sources`. File upload is not available through MCP, so use `sources upload` in this CLI. The server needs `Authorization: Bearer <token>`, plus `x-goog-user-project` when you use ADC. Access tokens last about one hour.

`auth print-access-token` supplies a fresh token from whichever credential source this CLI resolves:

```sh
gemini-notebook-cli auth print-access-token                 # the token only
gemini-notebook-cli auth print-access-token --format json   # token, type, expiry, project
gemini-notebook-cli auth print-access-token --format headers # {"Authorization": "...", "x-goog-user-project": "..."}
```

With `--format headers`, the `x-goog-user-project` entry appears only when a project is selected. ADC credentials need one, so the command rejects ADC without it.

## Claude Code, with automatic refresh

Claude Code's [`headersHelper`](https://code.claude.com/docs/en/mcp#use-dynamic-headers-for-custom-authentication) runs a command that must print a JSON object of string headers. It runs on every connection and again, once, after a `401` or `403`, and gives up after 10 seconds. `--format headers` produces exactly that object, so the token never goes stale:

```sh
claude mcp add-json --scope user gemini-notebook-api '{
  "type": "http",
  "url": "https://notebook.googleapis.com/mcp",
  "headersHelper": "gemini-notebook-cli auth print-access-token --format headers"
}'
```

With ADC, add `--project YOUR_PROJECT_ID` before `auth`.

Put the helper in user or local scope. For a server declared in a project `.mcp.json` or a plugin, Claude Code strips credential-looking environment variables (names containing `TOKEN`, `KEY`, `SECRET`, and similar) from the helper, so `GEMINI_NOTEBOOK_ACCESS_TOKEN` would not reach it; a stored `auth login` or ADC credential still works there. Project-scoped helpers also run only after you trust the folder. `gemini-notebook-cli` must be on `PATH` or given as an absolute path, because the helper's working directory depends on where the server is configured.

## Any client with static headers

Clients that cannot run a helper need the header values pasted in, and they expire in about an hour:

```sh
claude mcp add gemini-notebook-api --transport http https://notebook.googleapis.com/mcp \
  --header "Authorization: Bearer $(gemini-notebook-cli auth print-access-token)"
```

With ADC, add `--header "x-goog-user-project: YOUR_PROJECT_ID"`.

`print-access-token` prints a live credential on purpose, so it is the only command whose output is not redacted. It rejects `--dry-run`, which never loads credentials. The `headersHelper` behavior above comes from Claude Code's documentation and has not been run against a live Notebook MCP session.

See [Authentication](authentication.md) for the credential sources.
