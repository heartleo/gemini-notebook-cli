package cli

import (
	"encoding/json"
	"strings"

	"github.com/heartleo/gemini-notebook-cli/notebook"
)

func apiHint(apiError *notebook.APIError) string {
	for _, raw := range apiError.Status.Details {
		var detail struct {
			Reason string `json:"reason"`
		}
		if json.Unmarshal(raw, &detail) != nil {
			continue
		}
		switch detail.Reason {
		case "SERVICE_DISABLED":
			return "Enable notebook.googleapis.com in the selected quota project."
		case "ACCESS_TOKEN_SCOPE_INSUFFICIENT":
			return "Run auth login with notebook permissions; write commands require the notebook scope."
		case "USER_PROJECT_DENIED", "CONSUMER_INVALID":
			return "Use a quota project that this Google account can consume services on."
		case "WORKSPACE_ACCOUNT_NOT_SUPPORTED":
			return "Use a personal Google Account during this API preview."
		}
	}
	message := strings.ToLower(apiError.Status.Message)
	if strings.Contains(message, "workspace_account_not_supported") {
		return "Use a personal Google Account during this API preview."
	}
	if apiError.HTTPStatus == 404 && strings.Contains(message, "account not found") {
		return "Sign in to https://notebook.google.com once with the authorizing Google account."
	}
	switch apiError.HTTPStatus {
	case 401:
		return "Refresh the token or run auth login; inspect the selected credential source with whoami."
	case 403:
		return "Run whoami --check to inspect scopes, account identity, quota project, and API access."
	case 429:
		return "Respect the server retry delay and reduce the request rate; writes are not automatically retried."
	default:
		return "Inspect the service status and the resource name; use --dry-run to check the request."
	}
}
