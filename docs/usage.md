# Usage

The commands follow the methods that the Gemini Notebook API exposes during its Public Preview. Run `gemini-notebook-cli <command> --help` for every flag. See [Authentication](authentication.md) to sign in first.

## Notebooks

```sh
gemini-notebook-cli notebooks create --title "Episode 01 - Research"
gemini-notebook-cli notebooks list --all
gemini-notebook-cli notebooks list --filter "notebook.is_owner = true"
gemini-notebook-cli notebooks get NOTEBOOK_ID
gemini-notebook-cli notebooks rename NOTEBOOK_ID --title "Episode 01 - Evidence"
gemini-notebook-cli config set notebook NOTEBOOK_ID
```

Notebook arguments accept an ID or `notebooks/ID`. Commands that ingest or list sources can omit the notebook when `--notebook`, `GEMINI_NOTEBOOK_NOTEBOOK`, or the stored default is set. `notebook` and `source` are singular aliases for the command groups.

## Sources

```sh
gemini-notebook-cli sources add NOTEBOOK_ID --url https://example.org/public-page --title "Institutional source" --wait
gemini-notebook-cli sources add NOTEBOOK_ID --url "https://www.youtube.com/watch?v=VIDEO_ID"
gemini-notebook-cli sources add NOTEBOOK_ID --text "Research notes"
gemini-notebook-cli sources add NOTEBOOK_ID --text-file notes.md --wait
gemini-notebook-cli sources add NOTEBOOK_ID --text-file - --markdown
gemini-notebook-cli sources list NOTEBOOK_ID --all
gemini-notebook-cli sources get notebooks/NOTEBOOK_ID/sources/SOURCE_ID
gemini-notebook-cli sources wait notebooks/NOTEBOOK_ID/sources/SOURCE_ID --wait-timeout 10m
```

Web sources must be public HTTPS pages. YouTube imports require captions. The CLI checks URL shape; the service determines accessibility. Inline text is limited to 1,000,000 UTF-8 bytes; `.md` text files infer Markdown. Exactly one of `--url`, `--text`, and `--text-file` is required.

With a default notebook, `sources get SOURCE_ID` and `sources wait SOURCE_ID` also work. A resource name identifies a source; the API has no call that returns its text.

Ingestion is asynchronous. `--wait` polls until `ACTIVE`, reports terminal `FAILED` and `DELETING` states as failures, and times out after `--wait-timeout`. The created resource name is written to stderr before waiting, so you can resume with `sources wait` after an interruption. The default poll interval is two seconds; the minimum is one second. `ACTIVE` means the service finished ingesting the source. It says nothing about whether the content is accurate.

## Uploading files

```sh
gemini-notebook-cli sources upload NOTEBOOK_ID paper.pdf --title "Specialist paper" --wait
gemini-notebook-cli sources upload NOTEBOOK_ID archive.pdf --resumable --wait
gemini-notebook-cli sources upload scan.bin --mime-type image/png
```

Files must be nonempty regular files up to 200 MiB. Supported types include PDF, DOCX, PPTX, ODT, EPUB, RTF, HWP, CSV, text and Markdown, audio, images, and 3GPP video. The last example uses the default notebook.

Simple uploads stream the file body. `--resumable` uses the documented two-request protocol: create a session, then upload and finalize through the returned URL. The second request carries neither the bearer token nor the quota-project header. The CLI does not resume byte offsets across process restarts or persist authorized upload URLs. Uploads and other writes are never retried automatically, because an uncertain response could otherwise create duplicate sources.

## Output and automation

```sh
gemini-notebook-cli notebooks list --output text
gemini-notebook-cli notebooks list --page-size 20 --page-token PAGE_TOKEN
gemini-notebook-cli sources add NOTEBOOK_ID --text-file notes.md --dry-run
gemini-notebook-cli completion powershell
gemini-notebook-cli --version
```

JSON is the default. Results go to stdout; errors and source-created diagnostics go to stderr. In JSON mode, stderr carries one JSON object per diagnostic line. Text output uses tables for notebook and source results. Single-page lists keep `nextPageToken`; `--all` follows pages and detects token cycles.

A dry run validates request inputs and file sizes and prints a credential-free request plan. It does not load the keyring, authenticate, contact Google, or upload file contents. File plans show the filename, length, and MIME type, not binary contents. Interactive login, token printing, and local configuration changes reject `--dry-run`.

## Configuration

Non-secret defaults live at `os.UserConfigDir()/gemini-notebook-cli/config.json`. Override the location with `--config` or `GEMINI_NOTEBOOK_CONFIG`. The file holds only the project, notebook, and client-secret-file path. Flags override environment variables, which override stored defaults.

| Setting | Behavior |
| --- | --- |
| `--project` / `GEMINI_NOTEBOOK_PROJECT` | Optional quota project, sent as `x-goog-user-project`; required with ADC, where the ADC quota project is used if you set none. A project given to `auth login` is saved with the login and reused |
| `--notebook` / `GEMINI_NOTEBOOK_NOTEBOOK` | Default notebook |
| `--client-secret` / `GEMINI_NOTEBOOK_CLIENT_SECRET_FILE` | Desktop OAuth client JSON for `auth login` |
| `--endpoint` / `GEMINI_NOTEBOOK_ENDPOINT` | HTTPS API origin; loopback HTTP is allowed for testing |
| `--timeout` | HTTP timeout per request; default 60s |
| `--retries` | GET retries for 429/500/502/503/504; default 3 |

GET retries use exponential backoff with jitter and honor `Retry-After` and Google `RetryInfo`. A cooldown longer than 30 seconds returns the original error instead of waiting or retrying too early. Network failures and writes are not retried automatically. Ctrl+C cancels requests and processing waits.

## Exit codes

| Code | Meaning |
| --- | --- |
| `0` | Success |
| `1` | Runtime or service error |
| `2` | Invalid usage |
| `3` | Authentication or authorization failure |
| `4` | Resource not found |
| `5` | Quota exhausted |
| `6` | Source processing failed |
| `124` | Timeout |
| `130` | Cancelled |
