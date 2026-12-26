package jira_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/testutil"
)

func init() {
	for _, kind := range []string{"priority", "resolution"} {
		resource.AddTestSweepers("atlassian_jira_"+kind, &resource.Sweeper{
			Name: "atlassian_jira_" + kind,
			F:    func(string) error { return sweepNamedObjects(kind) },
		})
	}
}

// sweepNamedObjects deletes the priorities or resolutions that tests left.
func sweepNamedObjects(kind string) error {
	client, err := testutil.SweepClient()
	if err != nil {
		return fmt.Errorf("getting sweep client: %w", err)
	}
	ctx := context.Background()
	pages, err := client.GetAllPages(ctx, "/rest/api/3/"+kind+"/search")
	if err != nil {
		return fmt.Errorf("listing each %s for sweep: %w", kind, err)
	}

	type namedObject struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	var stale []namedObject
	replacement := ""
	for _, raw := range pages {
		var o namedObject
		if err := json.Unmarshal(raw, &o); err != nil {
			continue
		}
		if strings.HasPrefix(o.Name, "tf-acc-test-") {
			stale = append(stale, o)
		} else {
			replacement = o.ID
		}
	}
	for _, o := range stale {
		delPath := fmt.Sprintf("/rest/api/3/%s/%s", kind, atlassian.PathEscape(o.ID))
		if kind == "resolution" {
			delPath += "?replaceWith=" + atlassian.QueryEscape(replacement)
		}
		if _, err := client.DeleteWithStatus(ctx, delPath); err != nil {
			fmt.Printf("[WARN] Failed to delete %s %q (%s): %s\n", kind, o.Name, o.ID, err)
		}
	}
	return nil
}

// checkNamedObjectDestroyed checks that Jira no longer has the priority or resolution.
func checkNamedObjectDestroyed(kind string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		client, err := testutil.SweepClient()
		if err != nil {
			return err
		}
		for _, rs := range s.RootModule().Resources {
			if rs.Type != "atlassian_jira_"+kind {
				continue
			}
			var live struct {
				ID string `json:"id"`
			}
			status, err := client.GetWithStatus(context.Background(),
				fmt.Sprintf("/rest/api/3/%s/%s", kind, atlassian.PathEscape(rs.Primary.ID)), &live)
			if err != nil {
				return err
			}
			if status != http.StatusNotFound {
				return fmt.Errorf("%s %s still exists", kind, rs.Primary.ID)
			}
		}
		return nil
	}
}

func TestIntegrationPriorityResource_basic(t *testing.T) {
	testutil.SkipIfNoAcc(t)
	rName := acctest.RandomWithPrefix("tf-acc-test")
	config := func(description string) string {
		return fmt.Sprintf(`
data "atlassian_jira_custom_fields" "all" {}

resource "atlassian_jira_priority" "test" {
  name         = %q
  description  = %q
  status_color = "#FF5630"
}

data "atlassian_jira_priority" "test" {
  name = atlassian_jira_priority.test.name
}
`, rName, description)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             checkNamedObjectDestroyed("priority"),
		Steps: []resource.TestStep{
			{
				Config: config("original"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair("data.atlassian_jira_priority.test", "id", "atlassian_jira_priority.test", "id"),
					resource.TestCheckResourceAttrSet("data.atlassian_jira_custom_fields.all", "fields.0.is_locked"),
					resource.TestCheckResourceAttrSet("data.atlassian_jira_custom_fields.all", "fields.0.screens_count"),
				),
			},
			{
				Config: config("updated"),
				Check:  resource.TestCheckResourceAttr("atlassian_jira_priority.test", "description", "updated"),
			},
			{ResourceName: "atlassian_jira_priority.test", ImportState: true, ImportStateVerify: true},
		},
	})
}

func TestIntegrationResolutionResource_basic(t *testing.T) {
	testutil.SkipIfNoAcc(t)
	rName := acctest.RandomWithPrefix("tf-acc-test")
	config := func(description string) string {
		return fmt.Sprintf(`
resource "atlassian_jira_resolution" "test" {
  name        = %q
  description = %q
}

data "atlassian_jira_resolution" "test" {
  name = atlassian_jira_resolution.test.name
}
`, rName, description)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             checkNamedObjectDestroyed("resolution"),
		Steps: []resource.TestStep{
			{
				Config: config("original"),
				Check: resource.TestCheckResourceAttrPair("data.atlassian_jira_resolution.test", "id",
					"atlassian_jira_resolution.test", "id"),
			},
			{
				Config: config("updated"),
				Check:  resource.TestCheckResourceAttr("atlassian_jira_resolution.test", "description", "updated"),
			},
			{ResourceName: "atlassian_jira_resolution.test", ImportState: true, ImportStateVerify: true},
		},
	})
}
