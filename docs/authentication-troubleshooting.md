# Authentication troubleshooting

## Set up your own OAuth client

`auth login` needs a Desktop app OAuth client from your own Google Cloud project.

1. Use a personal Google account and sign in to [Gemini Notebook](https://notebook.google.com) once.
2. In [Google Auth Platform](https://console.cloud.google.com/auth/overview), select the project that will own the client and enable `notebook.googleapis.com` in it. Configure app branding, audience, and the `https://www.googleapis.com/auth/notebook` scope.
3. If the application's publishing status is Testing, add the authorizing account under Audience / Test users.
4. Create a **Desktop app** OAuth client and download its JSON outside any repository. A Web application client does not work with `auth login`, which redirects to a random `127.0.0.1` port.
5. Run `gemini-notebook-cli auth login --client-secret /absolute/path/client_secret.json` and complete Google's consent screen. Over SSH add `--no-browser` and paste the failed redirect URL back.
6. Run `gemini-notebook-cli whoami --check --require-write`. This checks scopes and read access; a successful write still needs a real create or update. If the service answers `403` and mentions a project or quota, add `--project YOUR_PROJECT_ID` and run it again. A project that differs from the one where the API is enabled keeps returning `403`.

Alternatively, pass your Desktop JSON to `gcloud auth application-default login --client-id-file=/absolute/path/client_secret.json --scopes=https://www.googleapis.com/auth/cloud-platform,https://www.googleapis.com/auth/notebook`, then select `--auth adc` when running the CLI.

## "This app is blocked"

Google shows `This app is blocked` before a token reaches the CLI. It is different from a Notebook API permission error: no Notebook request has been made yet. Enabling `notebook.googleapis.com` does not authorize the user either.

Check, in this order:

- The client is a **Desktop app** client in your own project, and the consent screen lists the `notebook` scope under Data Access.
- In Testing status, the account you sign in with is in the test-user list.
- The account is a personal Google Account. Workspace accounts are rejected during the Public Preview.
- You are using your own client. A client that belongs to another application does not inherit permission to request the Notebook scope.

If your own client is also blocked, read the exact authorization error and check the client type, consent configuration, requested scopes, test-user membership, and account policy. Do not try to bypass Google's blocking screen. API keys and service accounts are not supported for this user-account API.

## "Google hasn't verified this app"

This is Google's warning for an application that is still being tested or has not been verified. When you use your own client you are the developer, so it is safe to continue.

From Google's documentation:

- An external app whose publishing status is Testing gets refresh tokens that expire after 7 days, so `auth login` has to be repeated about once a week. Apps that request only name, email, and profile scopes are exempt; this CLI also requests `notebook`.
- A published app that is not verified shows an unverified-app screen and is limited to 100 new users until Google verifies it. Verification needs a privacy policy URL and proof of site ownership, and can take months.

## Common API errors

| Error | Meaning and fix |
| --- | --- |
| `403` with `WORKSPACE_ACCOUNT_NOT_SUPPORTED` | The request was authenticated with a Google Workspace account. Use a personal Google Account. |
| `404` with `Account not found for user.` | The account has never opened Gemini Notebook. Sign in at https://notebook.google.com once. |
| `403` with `SERVICE_DISABLED` | `notebook.googleapis.com` is not enabled in the project in use. Enable it there. |
| `403` with `USER_PROJECT_DENIED` or `CONSUMER_INVALID` | The quota project cannot be used by this account. Choose another with `--project`. |
| `403` with `ACCESS_TOKEN_SCOPE_INSUFFICIENT` | The token lacks the scope for the call. Run `auth login` again; write commands need `notebook`, not `notebook.readonly`. |
| `401` | The token is invalid or expired. Run `auth login` again, or mint a new token. |

`whoami --check` shows which scopes, identity, and project the selected credentials carry.

## References

- [Notebook authentication and Desktop client setup](https://developers.google.com/notebook/docs/authentication)
- [Notebook quickstart and ADC scope combination](https://developers.google.com/notebook/docs/quickstart)
- [OAuth for Desktop apps](https://developers.google.com/identity/protocols/oauth2/native-app)
- [ADC troubleshooting: access blocked when using scopes](https://docs.cloud.google.com/docs/authentication/troubleshoot-adc#access_blocked_when_using_scopes)
- [Unverified apps](https://support.google.com/cloud/answer/7454865)
- [OAuth 2.0 refresh token expiration](https://developers.google.com/identity/protocols/oauth2#expiration)
