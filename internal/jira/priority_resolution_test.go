package jira_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/testutil"
)

// namedObjectServer mocks the priority and resolution APIs, which have the same
// shape: a create that answers with the ID alone, a read and an update by ID, a
// list, a search, and a delete that Jira finishes in a task.
type namedObjectServer struct {
	mu      sync.Mutex
	kind    string
	objects map[string]map[string]interface{}
	nextID  int
	deletes []string
}

func newNamedObjectServer(t *testing.T, kind string) *namedObjectServer {
	t.Helper()
	s := &namedObjectServer{kind: kind, nextID: 10001, objects: map[string]map[string]interface{}{
		"1": {"id": "1", "name": "Existing", "description": "Already there", "statusColor": "#FF0000", "avatarId": 5, "isDefault": true},
	}}
	server := httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(server.Close)
	t.Setenv("ATLASSIAN_URL", server.URL)
	t.Setenv("ATLASSIAN_USER", "test@test.com")
	t.Setenv("ATLASSIAN_TOKEN", "test-token")
	return s
}

func (s *namedObjectServer) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	base := "/rest/api/3/" + s.kind
	id := strings.TrimPrefix(r.URL.Path, base+"/")
	w.Header().Set("Content-Type", "application/json")
	reply := func(v interface{}) { json.NewEncoder(w).Encode(v) } //nolint:errcheck

	list := []map[string]interface{}{}
	for _, o := range s.objects {
		if r.URL.Query().Get("onlyDefault") != "true" || o["isDefault"] == true {
			list = append(list, o)
		}
	}

	switch {
	case r.Method == "POST" && r.URL.Path == base:
		var body map[string]interface{}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["name"] == "" ||
			(s.kind == "priority" && body["avatarId"] == nil) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		body["id"] = fmt.Sprint(s.nextID)
		s.nextID++
		s.objects[body["id"].(string)] = body
		w.WriteHeader(http.StatusCreated)
		reply(map[string]interface{}{"id": body["id"]})
	case r.Method == "GET" && r.URL.Path == "/rest/api/3/avatar/priority/system":
		reply(map[string]interface{}{"system": []map[string]string{{"id": "9"}, {"id": "10"}}})
	case r.Method == "GET" && r.URL.Path == base:
		reply(list)
	case r.Method == "GET" && r.URL.Path == base+"/search":
		reply(map[string]interface{}{"isLast": true, "values": list})
	case r.Method == "GET" && s.objects[id] != nil:
		reply(s.objects[id])
	case r.Method == "PUT" && s.objects[id] != nil:
		var body map[string]interface{}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		for k, v := range body {
			s.objects[id][k] = v
		}
		w.WriteHeader(http.StatusNoContent)
	case r.Method == "POST" && r.URL.Path == "/rest/api/3/search/jql":
		reply(map[string]interface{}{"issues": []interface{}{}})
	case r.Method == "DELETE" && s.objects[id] != nil:
		if s.kind == "resolution" && s.objects[r.URL.Query().Get("replaceWith")] == nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		delete(s.objects, id)
		s.deletes = append(s.deletes, id)
		w.Header().Set("Location", "https://example.atlassian.net/rest/api/3/task/10010")
		w.WriteHeader(http.StatusSeeOther)
	case r.Method == "GET" && r.URL.Path == "/rest/api/3/task/10010":
		reply(map[string]string{"status": "COMPLETE"})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// checkOnlyExistingLeft checks that the destroy removed what the test created
// and left the object that was there before.
func (s *namedObjectServer) checkOnlyExistingLeft(*terraform.State) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.objects) != 1 || s.objects["1"] == nil {
		return fmt.Errorf("Jira holds %v after the destroy, want only ID 1", s.objects)
	}
	return nil
}

func (s *namedObjectServer) drop(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.objects, id)
}

func TestAccPriorityResource_lifecycle(t *testing.T) {
	name := "tf-test-" + acctest.RandStringFromCharSet(8, acctest.CharSetAlphaNum)
	s := newNamedObjectServer(t, "priority")
	const address = "atlassian_jira_priority.test"
	config := func(name, extra string) string {
		return fmt.Sprintf(`resource "atlassian_jira_priority" "test" {
  name = %q
  %s
}`, name, extra)
	}
	noop := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, plancheck.ResourceActionNoop)}}
	update := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate)}}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             s.checkOnlyExistingLeft,
		Steps: []resource.TestStep{
			{
				Config:      config(name, `status_color = "red"`),
				ExpectError: regexp.MustCompile("hexadecimal"),
			},
			{
				Config: config(name, `status_color = "#ff5630"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "id", "10001"),
					resource.TestCheckResourceAttr(address, "description", ""),
					resource.TestCheckResourceAttr(address, "avatar_id", "9"),
				),
			},
			{
				// Jira holding the color in another case is not a change.
				PreConfig: func() {
					s.mu.Lock()
					defer s.mu.Unlock()
					s.objects["10001"]["statusColor"] = "#FF5630"
				},
				Config:           config(name, `status_color = "#ff5630"`),
				ConfigPlanChecks: noop,
			},
			{
				Config:           config(name+"-new", "status_color = \"#0065FF\"\n  description = \"Changed\"\n  avatar_id = 12"),
				ConfigPlanChecks: update,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "id", "10001"),
					resource.TestCheckResourceAttr(address, "name", name+"-new"),
					resource.TestCheckResourceAttr(address, "description", "Changed"),
					resource.TestCheckResourceAttr(address, "avatar_id", "12"),
				),
			},
			{ResourceName: address, ImportState: true, ImportStateVerify: true},
			{
				// Deleted outside Terraform: the next apply creates it again.
				PreConfig: func() { s.drop("10001") },
				Config:    config(name, `status_color = "#0065FF"`),
				Check:     resource.TestCheckResourceAttr(address, "id", "10002"),
			},
		},
	})
}

func TestAccResolutionResource_lifecycle(t *testing.T) {
	name := "tf-test-" + acctest.RandStringFromCharSet(8, acctest.CharSetAlphaNum)
	s := newNamedObjectServer(t, "resolution")
	const address = "atlassian_jira_resolution.test"
	config := func(name, description string) string {
		return fmt.Sprintf(`resource "atlassian_jira_resolution" "test" {
  name        = %q
  description = %q
}`, name, description)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             s.checkOnlyExistingLeft,
		Steps: []resource.TestStep{
			{
				Config: config(name, "First"),
				Check:  resource.TestCheckResourceAttr(address, "id", "10001"),
			},
			{
				Config: config(name+"-new", "Second"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "id", "10001"),
					resource.TestCheckResourceAttr(address, "name", name+"-new"),
					resource.TestCheckResourceAttr(address, "description", "Second"),
				),
			},
			{ResourceName: address, ImportState: true, ImportStateVerify: true},
			{
				PreConfig: func() { s.drop("10001") },
				Config:    config(name, "First"),
				Check:     resource.TestCheckResourceAttr(address, "id", "10002"),
			},
		},
	})
}

func TestAccPriorityDataSource(t *testing.T) {
	newNamedObjectServer(t, "priority")
	const address = "data.atlassian_jira_priority.test"
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `data "atlassian_jira_priority" "test" { name = "Existing" }`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "id", "1"),
					resource.TestCheckResourceAttr(address, "description", "Already there"),
					resource.TestCheckResourceAttr(address, "status_color", "#FF0000"),
					resource.TestCheckResourceAttr(address, "avatar_id", "5"),
					resource.TestCheckResourceAttr(address, "is_default", "true"),
				),
			},
			{
				Config:      `data "atlassian_jira_priority" "test" { name = "Exist" }`,
				ExpectError: regexp.MustCompile("Priority not found"),
			},
		},
	})
}

func TestAccResolutionDataSource(t *testing.T) {
	newNamedObjectServer(t, "resolution")
	const address = "data.atlassian_jira_resolution.test"
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `data "atlassian_jira_resolution" "test" { name = "Existing" }`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "id", "1"),
					resource.TestCheckResourceAttr(address, "description", "Already there"),
				),
			},
			{
				Config:      `data "atlassian_jira_resolution" "test" { name = "Exist" }`,
				ExpectError: regexp.MustCompile("Resolution not found"),
			},
		},
	})
}
