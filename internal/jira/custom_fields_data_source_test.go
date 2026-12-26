package jira_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/testutil"
)

// TestAccCustomFieldsDataSource lists fields over two pages with their usage.
func TestAccCustomFieldsDataSource(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/rest/api/3/field/search" || q.Get("type") != "custom" || q.Get("query") != "te am" ||
			q.Get("expand") != "searcherKey,isLocked,screensCount,contextsCount,lastUsed" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if q.Get("startAt") == "0" {
			fmt.Fprint(w, `{"startAt":0,"maxResults":1,"total":2,"isLast":false,"values":[{"id":"customfield_1","name":"A",
				"description":"d","searcherKey":"s","schema":{"custom":"t"},"isLocked":true,"screensCount":3,"contextsCount":1,
				"lastUsed":{"type":"TRACKED","value":"2026-01-02T03:04:05.000+0000"}}]}`)
			return
		}
		fmt.Fprint(w, `{"startAt":1,"maxResults":1,"total":2,"isLast":true,"values":[{"id":"customfield_2","name":"B",
			"isLocked":false,"screensCount":0,"contextsCount":0,"lastUsed":{"type":"NO_INFORMATION"}}]}`)
	}))
	defer server.Close()
	t.Setenv("ATLASSIAN_URL", server.URL)
	t.Setenv("ATLASSIAN_USER", "test@test.com")
	t.Setenv("ATLASSIAN_TOKEN", "test-token")

	const address = "data.atlassian_jira_custom_fields.test"
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: `data "atlassian_jira_custom_fields" "test" { query = "te am" }`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(address, "fields.#", "2"),
				resource.TestCheckResourceAttr(address, "fields.0.id", "customfield_1"),
				resource.TestCheckResourceAttr(address, "fields.0.type", "t"),
				resource.TestCheckResourceAttr(address, "fields.0.is_locked", "true"),
				resource.TestCheckResourceAttr(address, "fields.0.screens_count", "3"),
				resource.TestCheckResourceAttr(address, "fields.0.contexts_count", "1"),
				resource.TestCheckResourceAttr(address, "fields.0.last_used", "2026-01-02T03:04:05.000+0000"),
				resource.TestCheckResourceAttr(address, "fields.1.is_locked", "false"),
				resource.TestCheckNoResourceAttr(address, "fields.1.last_used"),
			),
		}},
	})
}
