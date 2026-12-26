package jira

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

// guardReply is what guardServer answers to one request. Location is the task
// Jira names when it finishes a delete later.
type guardReply struct {
	status   int
	body     string
	location string
}

// guardServer answers each "METHOD /path" with its replies in turn, repeating
// the last. A request that has none fails the test.
type guardServer struct {
	t        *testing.T
	mu       sync.Mutex
	replies  map[string][]guardReply
	requests []string
	bodies   map[string]string
}

func newGuardServer(t *testing.T, replies map[string][]guardReply) (*guardServer, *atlassian.Client) {
	t.Helper()
	g := &guardServer{t: t, replies: replies, bodies: map[string]string{}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		defer g.mu.Unlock()
		key := r.Method + " " + r.URL.Path
		full := key
		if r.URL.RawQuery != "" {
			full += "?" + r.URL.RawQuery
		}
		g.requests = append(g.requests, full)
		if r.Method == http.MethodPost {
			var body json.RawMessage
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("%s: decoding body: %s", key, err)
			}
			g.bodies[key] = string(body)
		}
		queue := g.replies[key]
		if len(queue) == 0 {
			t.Errorf("unexpected request %s", full)
			w.WriteHeader(http.StatusTeapot)
			return
		}
		if len(queue) > 1 {
			g.replies[key] = queue[1:]
		}
		reply := queue[0]
		if reply.location != "" {
			w.Header().Set("Location", reply.location)
		}
		w.WriteHeader(reply.status)
		if reply.body != "" {
			w.Write([]byte(reply.body)) //nolint:errcheck
		}
	}))
	t.Cleanup(server.Close)

	client, err := atlassian.NewClient(atlassian.ClientConfig{URL: server.URL, User: "test@test.com", Token: "test-token"})
	if err != nil {
		t.Fatal(err)
	}
	return g, client
}

func (g *guardServer) sent(prefix string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, r := range g.requests {
		if strings.HasPrefix(r, prefix) {
			return true
		}
	}
	return false
}

// runDelete destroys the resource whose state is model and returns the errors as text.
func runDelete(t *testing.T, r resource.Resource, model interface{}) string {
	t.Helper()
	ctx := context.Background()
	var schemaResp resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &schemaResp)
	state := tfsdk.State{Schema: schemaResp.Schema}
	if diags := state.Set(ctx, model); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	resp := resource.DeleteResponse{State: state}
	r.Delete(ctx, resource.DeleteRequest{State: state}, &resp)
	var text []string
	for _, d := range resp.Diagnostics.Errors() {
		text = append(text, d.Summary()+"\n"+d.Detail())
	}
	return strings.Join(text, "\n")
}

const (
	noIssues = `{"issues":[]}`
	oneIssue = `{"issues":[{"id":"1","key":"OPS-7"}]}`
	search   = "POST /rest/api/3/search/jql"
)

func ok(body string) []guardReply { return []guardReply{{status: http.StatusOK, body: body}} }

// guardCase is one destroy: what Jira answers, the request that would delete the
// object, whether it should be sent, and the text the error should have.
type guardCase struct {
	name    string
	replies map[string][]guardReply
	deletes bool
	want    string
}

func runGuardCases(t *testing.T, deletePrefix string, model interface{},
	build func(*atlassian.Client) resource.Resource, cases []guardCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g, client := newGuardServer(t, tc.replies)
			got := runDelete(t, build(client), model)
			if tc.want == "" && got != "" {
				t.Errorf("destroy failed: %s", got)
			}
			if tc.want != "" && !strings.Contains(got, tc.want) {
				t.Errorf("error = %q, want it to contain %q", got, tc.want)
			}
			if sent := g.sent(deletePrefix); sent != tc.deletes {
				t.Errorf("delete sent = %v, want %v; requests: %v", sent, tc.deletes, g.requests)
			}
		})
	}
}

func TestProjectDelete_Guard(t *testing.T) {
	const get, del = "GET /rest/api/3/project/OPS", "DELETE /rest/api/3/project/OPS"
	model := projectResourceModel{ID: types.StringValue("10001"), Key: types.StringValue("OPS"), Name: types.StringValue("Operations")}
	build := func(c *atlassian.Client) resource.Resource { return &projectResource{client: c} }
	runGuardCases(t, del, &model, build, []guardCase{
		{"empty project", map[string][]guardReply{get: ok(`{"id":"10001"}`), search: ok(noIssues), del: {{status: 204}}}, true, ""},
		{"has issues", map[string][]guardReply{get: ok(`{"id":"10001"}`), search: ok(oneIssue)}, false, "for example OPS-7"},
		{"search refused", map[string][]guardReply{get: ok(`{"id":"10001"}`), search: {{status: 400, body: "bad JQL"}}}, false, "cannot tell whether it is in use"},
		{"search not found", map[string][]guardReply{get: ok(`{"id":"10001"}`), search: {{status: 404}}}, false, "cannot tell whether it is in use"},
		{"already gone", map[string][]guardReply{get: {{status: 404}}}, false, ""},
		{"project unreadable", map[string][]guardReply{get: {{status: 403}}}, false, "cannot tell whether it is in use"},
	})
}

// TestFindIssueMatching_EmptyPages reads past an empty page that is not the last,
// and gives up rather than call an endless search empty.
func TestFindIssueMatching_EmptyPages(t *testing.T) {
	empty := guardReply{status: 200, body: `{"issues":[],"nextPageToken":"t2"}`}
	g, client := newGuardServer(t, map[string][]guardReply{search: {empty, {status: 200, body: oneIssue}}})
	key, err := findIssueMatching(context.Background(), client, `project = "OPS"`)
	if err != nil || key != "OPS-7" {
		t.Errorf("got %q, %v; want OPS-7", key, err)
	}
	if !strings.Contains(g.bodies[search], `"nextPageToken":"t2"`) || !strings.Contains(g.bodies[search], `"jql":"project = \"OPS\""`) {
		t.Errorf("second request body = %s", g.bodies[search])
	}

	_, client = newGuardServer(t, map[string][]guardReply{search: {empty}})
	if _, err := findIssueMatching(context.Background(), client, `project = "OPS"`); err == nil {
		t.Error("an endless search returned no error")
	}
}

func TestStatusDelete_Guard(t *testing.T) {
	const (
		usage = "GET /rest/api/3/statuses/10008/workflowUsages"
		names = "POST /rest/api/3/workflows"
		find  = "GET /rest/api/3/statuses/search"
		del   = "DELETE /rest/api/3/statuses?id=10008"
		// The mock matches on the path alone.
		delPath = "DELETE /rest/api/3/statuses"
		unused  = `{"statusId":"10008","workflows":{"values":[]}}`
		used    = `{"statusId":"10008","workflows":{"values":[{"id":"wf-1"}]}}`
		present = `{"isLast":true,"values":[{"id":"10008","name":"Agent Ready","statusCategory":"TODO"}]}`
	)
	model := statusResourceModel{ID: types.StringValue("10008"), Name: types.StringValue("Agent Ready"),
		Description: types.StringValue(""), StatusCategory: types.StringValue("TODO")}
	build := func(c *atlassian.Client) resource.Resource { return &statusResource{client: c} }
	refused := []guardReply{{status: 400, body: "status is in use"}}
	runGuardCases(t, del, &model, build, []guardCase{
		{"unused", map[string][]guardReply{usage: ok(unused), delPath: {{status: 204}}}, true, ""},
		{"used, named", map[string][]guardReply{usage: ok(used), names: ok(`{"workflows":[{"id":"wf-1","name":"Software"}]}`)}, false, "These workflows use it: Software."},
		{"used, name unreadable", map[string][]guardReply{usage: ok(used), names: {{status: 400}}}, false, "These workflows use it: wf-1."},
		{"usage unreadable", map[string][]guardReply{usage: {{status: 403}}}, false, "cannot tell whether it is in use"},
		{"usage missing from the answer", map[string][]guardReply{usage: ok(`{}`)}, false, "cannot tell whether it is in use"},
		{"already gone, 400", map[string][]guardReply{usage: {{status: 404}}, delPath: refused, find: ok(`{"isLast":true,"values":[]}`)}, true, ""},
		// Before, any 400 passed for success and Terraform forgot a status Jira kept.
		{"Jira refuses", map[string][]guardReply{usage: ok(unused), delPath: refused, find: ok(present)}, true, "status is in use"},
		{"Jira refuses, status unreadable", map[string][]guardReply{usage: ok(unused), delPath: refused, find: {{status: 403}}}, true, "status is in use"},
	})
}

func TestCustomFieldDelete_Guard(t *testing.T) {
	const find, trash = "GET /rest/api/3/field/search", "POST /rest/api/3/field/customfield_10100/trash"
	field := func(usage string) []guardReply {
		return ok(`{"values":[{"id":"customfield_10100","schema":{"customId":10100},` + usage + `}]}`)
	}
	const free = `"isLocked":false,"screensCount":0`
	model := customFieldResourceModel{ID: types.StringValue("customfield_10100"), Name: types.StringValue("Team")}
	build := func(c *atlassian.Client) resource.Resource { return &customFieldResource{client: c} }
	gone := []guardReply{{status: 200, body: `{}`}}
	runGuardCases(t, trash, &model, build, []guardCase{
		{"unused", map[string][]guardReply{find: field(free + `,"searcherKey":"s"`), search: ok(noIssues), trash: gone}, true, ""},
		{"has values", map[string][]guardReply{find: field(free + `,"searcherKey":"s"`), search: ok(oneIssue)}, false, "cf[10100] is not EMPTY"},
		{"search refused", map[string][]guardReply{find: field(free + `,"searcherKey":"s"`), search: {{status: 400}}}, false, "cannot tell"},
		{"locked", map[string][]guardReply{find: field(`"isLocked":true,"screensCount":0`)}, false, "locks it"},
		{"on a screen", map[string][]guardReply{find: field(`"isLocked":false,"screensCount":2`)}, false, "It is on 2 screen(s)"},
		{"usage missing", map[string][]guardReply{find: field(`"searcherKey":"s"`)}, false, "cannot tell"},
		{"no searcher, never used", map[string][]guardReply{find: field(free + `,"lastUsed":{"type":"NO_INFORMATION"}`), trash: gone}, true, ""},
		{"no searcher, used", map[string][]guardReply{find: field(free + `,"lastUsed":{"type":"TRACKED","value":"2026-01-02T03:04:05.000+0000"}`)}, false, "last changed on 2026-01-02"},
		{"no searcher, not tracked", map[string][]guardReply{find: field(free + `,"lastUsed":{"type":"NOT_TRACKED"}`)}, false, "cannot tell"},
		{"already gone", map[string][]guardReply{find: ok(`{"values":[]}`)}, false, ""},
		{"trash refused", map[string][]guardReply{find: field(free + `,"searcherKey":"s"`), search: ok(noIssues), trash: {{status: 403, body: "no"}}}, true, "Error moving custom field to the trash"},
	})
}
