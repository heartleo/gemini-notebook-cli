# Authentication

The Gemini Notebook API accepts only OAuth 2.0 bearer tokens, not API keys. During the Public Preview it works only with a personal Google Account that has signed in to [Gemini Notebook](https://notebook.google.com) at least once. Enable `notebook.googleapis.com` in the Google Cloud project that owns your OAuth client.

A quota project (the `x-goog-user-project` header) is optional. Google documents it as required only with Application Default Credentials, so the CLI asks for one only for ADC and sends it for any credential when you select one with `--project`, `GEMINI_NOTEBOOK_PROJECT`, or `config set project`. If the service rejects a request for lack of one, set it and retry.

Choose one credential source:

| Source | Use it when |
| --- | --- |
| `auth login` with a Desktop OAuth client | You want a stored, refreshing login on a machine with an OS credential store |
| Application Default Credentials | You already use `gcloud` |
| `GEMINI_NOTEBOOK_ACCESS_TOKEN` | CI, short-lived automation, or a token minted elsewhere |

## OAuth login

`auth login` uses the system browser, authorization code with PKCE, and a loopback redirect on `127.0.0.1`. Tokens are stored only in the OS credential store.

The OAuth client is selected in this order:

1. `--client-secret /path/to/client_secret.json`
2. `GEMINI_NOTEBOOK_CLIENT_SECRET_FILE`
3. `gemini-notebook-cli config set client-secret-file /path/to/client_secret.json` (stores the path, never the contents)

If none is set, `auth login` exits with code 2 and tells you what to provide. To create your own, follow the steps in [Quick start](../README.md#quick-start) or [Troubleshooting](authentication-troubleshooting.md#set-up-your-own-oauth-client).

```sh
gemini-notebook-cli auth login --client-secret /path/to/client_secret.json
gemini-notebook-cli whoami --check --require-write
```

`--readonly` requests only `notebook.readonly`. `--login-timeout 5m` bounds the interactive flow. `--no-interactive` fails immediately rather than prompting, including in CI and agent runs.

Over SSH, or in any shell without a local browser, use `--no-browser`. Open the printed URL on your own machine and approve access. The browser then fails to load `http://127.0.0.1:PORT/oauth/callback?code=...&state=...`; copy that full URL from the address bar and paste it into the terminal. The CLI accepts it only if the host, port, path, and `state` match this login. If the browser runs on the same machine, the loopback listener completes the login without any pasting.

A Desktop client ID only identifies an application and grants no access. Give automation the JSON path, never an authorization code or token.

## Application Default Credentials

```sh
gcloud services enable notebook.googleapis.com --project=YOUR_PROJECT_ID
gcloud auth application-default login --scopes=https://www.googleapis.com/auth/cloud-platform,https://www.googleapis.com/auth/notebook
gemini-notebook-cli --auth adc --project YOUR_PROJECT_ID notebooks list
```

ADC created without the Notebook scope is insufficient, and the CLI does not change other tools' ADC or silently add scopes. If gcloud's default client is blocked for the Notebook scope, pass your own Desktop client: `gcloud auth application-default login --client-id-file=/path/to/client_secret.json --scopes=...`.

## Temporary access token

Set `GEMINI_NOTEBOOK_ACCESS_TOKEN` in the calling environment, and `GEMINI_NOTEBOOK_PROJECT` too if the token came from `gcloud` ADC. An explicit `--access-token` overrides the environment value; environment variables keep literal tokens out of shell history.

## Resolution and storage

In `--auth auto` mode, resolution is: explicit token flag, token environment variable, this CLI's OS-keyring OAuth credentials, then ADC. `--auth oauth` (alias `oauth2`), `--auth adc`, or `--auth token` selects a provider explicitly. Credentials are not loaded for `--help` or REST `--dry-run`.

Every OS credential-store call is bounded to two seconds. If the store hangs, for example a locked Secret Service session on a headless Linux host, it is skipped for the rest of the command and `auto` falls through to ADC. The CLI does not fall back to plaintext refresh-token files; on such machines use ADC or an environment token. `auth login` checks the store before it prints the authorization URL, so a host without a usable store fails at once instead of after you have approved access.

`auth logout` removes only this CLI's OAuth entry.

## Check identity and permissions

```sh
gemini-notebook-cli whoami
gemini-notebook-cli auth status --check
gemini-notebook-cli whoami --check --require-write
```

Local status reports the selected credential source and configuration without exposing credentials. A `settings` object labels each value with where it came from: `flag`, `env`, `config`, `default`, `unset`, plus `keyring` and `adc` for values that arrive with credentials. Access tokens are shown only as `[set]`.

`--check` refreshes the token if needed, inspects Google's observed identity and scopes, and performs a read-only notebook-list request. `--require-write` also requires the `notebook` write scope. It does not create data or claim to have verified a particular write operation: `writeOperationChecked` remains false.

JSON API errors include actionable hints for insufficient scope, disabled API, unsupported Workspace accounts, inaccessible quota projects, and first Notebook sign-in. A valid token is not proof that the API is enabled or that the selected project is usable.

Credentials the process resolves or receives (access and refresh tokens, authorization codes, PKCE verifiers, OAuth client secrets, and resumable upload URLs) are registered and replaced with `[REDACTED]` in results, dry-run plans, and error output, including their JSON- and URL-escaped forms.
