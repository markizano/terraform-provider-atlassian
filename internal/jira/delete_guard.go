package jira

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

// The delete guard keeps the provider from deleting something Jira still uses.
// Some of Jira's deletes succeed on an object in use and take its data along,
// so the provider checks first. The guard fails closed: when it cannot tell
// whether an object is in use, it refuses the delete.

// maxGuardSearchPages bounds how many empty pages findIssueMatching reads. Jira's
// search can return an empty page that is not the last one.
const maxGuardSearchPages = 10

// keepInJiraHint tells the user how to drop an object from Terraform only.
const keepInJiraHint = "To stop managing it without deleting it, use a `removed` block or `terraform state rm`."

type issueSearchRequest struct {
	JQL           string   `json:"jql"`
	MaxResults    int      `json:"maxResults"`
	Fields        []string `json:"fields"`
	NextPageToken string   `json:"nextPageToken,omitempty"`
}

type issueSearchResponse struct {
	Issues []struct {
		Key string `json:"key"`
	} `json:"issues"`
	NextPageToken string `json:"nextPageToken"`
}

// findIssueMatching returns the key of one issue that matches jql, or "" when
// none does. Jira returns only issues the provider's account can browse.
func findIssueMatching(ctx context.Context, client *atlassian.Client, jql string) (string, error) {
	body := issueSearchRequest{JQL: jql, MaxResults: 1, Fields: []string{"key"}}
	for page := 0; page < maxGuardSearchPages; page++ {
		var found issueSearchResponse
		status, err := client.PostWithStatus(ctx, "/rest/api/3/search/jql", body, &found, atlassian.Idempotent())
		if err != nil {
			return "", err
		}
		if status == http.StatusNotFound {
			return "", errors.New("the issue search answered 404")
		}
		if len(found.Issues) > 0 {
			return found.Issues[0].Key, nil
		}
		if found.NextPageToken == "" {
			return "", nil
		}
		body.NextPageToken = found.NextPageToken
	}
	return "", fmt.Errorf("the issue search returned %d empty pages without ending", maxGuardSearchPages)
}

// refuseIfIssuesMatch returns an error when an issue matches jql, or when the
// search fails. The object is what the delete is about, such as `priority "High"`.
func refuseIfIssuesMatch(ctx context.Context, client *atlassian.Client, object, jql string) diag.Diagnostics {
	key, err := findIssueMatching(ctx, client, jql)
	if err != nil {
		return usageUnknown(object, err)
	}
	if key != "" {
		return inUse(object, fmt.Sprintf("Issues use it, for example %s. Find them all with this JQL: %s", key, jql))
	}
	return nil
}

// inUse is the error for an object that is still in use.
func inUse(object, why string) diag.Diagnostics {
	return diag.Diagnostics{diag.NewErrorDiagnostic(
		fmt.Sprintf("Refusing to delete %s: it is in use", object),
		fmt.Sprintf("%s\n\nNothing was deleted. %s", why, keepInJiraHint))}
}

// usageUnknown is the error for an object whose use cannot be determined.
func usageUnknown(object string, err error) diag.Diagnostics {
	return diag.Diagnostics{diag.NewErrorDiagnostic(
		fmt.Sprintf("Refusing to delete %s: cannot tell whether it is in use", object),
		fmt.Sprintf("%s\n\nNothing was deleted. %s", err, keepInJiraHint))}
}

// deleteAndWait sends a DELETE that Jira may finish in an asynchronous task, and
// waits for that task. A 404 means the object is already gone.
func deleteAndWait(ctx context.Context, client *atlassian.Client, apiPath string) error {
	// NoRedirect: Jira answers 303 with the task's URL. WaitForTask reads the task.
	resp, err := client.Do(ctx, http.MethodDelete, apiPath, nil, atlassian.NoRedirect())
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil
	}
	if resp.StatusCode != http.StatusSeeOther && (resp.StatusCode < 200 || resp.StatusCode >= 300) {
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			return fmt.Errorf("HTTP %d, and reading Jira's answer failed: %w", resp.StatusCode, err)
		}
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}

	taskID := taskIDFromLocation(resp.Header.Get("Location"))
	if taskID == "" {
		if resp.StatusCode == http.StatusSeeOther || resp.StatusCode == http.StatusAccepted {
			return fmt.Errorf("the delete started (HTTP %d), but Jira named no task to wait for; "+
				"plan again to see what Jira holds", resp.StatusCode)
		}
		return nil
	}
	return client.WaitForTask(ctx, taskID)
}
