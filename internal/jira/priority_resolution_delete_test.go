package jira

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

const taskURL = "https://example.atlassian.net/rest/api/3/task/10010"

func TestPriorityDelete_Guard(t *testing.T) {
	const get, del, task = "GET /rest/api/3/priority/3", "DELETE /rest/api/3/priority/3", "GET /rest/api/3/task/10010"
	model := priorityResourceModel{ID: types.StringValue("3"), Name: types.StringValue("Medium"),
		Description: types.StringValue(""), StatusColor: types.StringValue("#FFAB00"), AvatarID: types.Int64Null()}
	build := func(c *atlassian.Client) resource.Resource { return &priorityResource{client: c} }
	live := ok(`{"id":"3","name":"Medium"}`)
	accepted := []guardReply{{status: 303, location: taskURL}}
	runGuardCases(t, del, &model, build, []guardCase{
		{"unused, waits for the task", map[string][]guardReply{get: live, search: ok(noIssues), del: accepted, task: ok(`{"status":"COMPLETE"}`)}, true, ""},
		{"the task fails", map[string][]guardReply{get: live, search: ok(noIssues), del: accepted, task: ok(`{"status":"FAILED","message":"boom"}`)}, true, "boom"},
		{"no task named", map[string][]guardReply{get: live, search: ok(noIssues), del: {{status: 202}}}, true, "named no task"},
		{"used", map[string][]guardReply{get: live, search: ok(oneIssue)}, false, "priority = 3"},
		{"default", map[string][]guardReply{get: ok(`{"id":"3","isDefault":true}`)}, false, "default priority"},
		{"already gone", map[string][]guardReply{get: {{status: 404}}}, false, ""},
		{"Jira refuses", map[string][]guardReply{get: live, search: ok(noIssues), del: {{status: 409, body: "being deleted"}}}, true, "HTTP 409: being deleted"},
	})
}

func TestResolutionDelete_Guard(t *testing.T) {
	const (
		list    = "GET /rest/api/3/resolution"
		def     = "GET /rest/api/3/resolution/search"
		delPath = "DELETE /rest/api/3/resolution/10001"
		task    = "GET /rest/api/3/task/10010"
		two     = `[{"id":"10001","name":"Won't Do"},{"id":"10000","name":"Done"}]`
	)
	model := resolutionModel{ID: types.StringValue("10001"), Name: types.StringValue("Won't Do"), Description: types.StringValue("")}
	build := func(c *atlassian.Client) resource.Resource { return &resolutionResource{client: c} }
	none := ok(`{"isLast":true,"values":[]}`)
	runGuardCases(t, delPath+"?replaceWith=10000", &model, build, []guardCase{
		{"unused, waits for the task", map[string][]guardReply{list: ok(two), def: none, search: ok(noIssues),
			delPath: {{status: 303, location: taskURL}}, task: ok(`{"status":"COMPLETE"}`)}, true, ""},
		{"used", map[string][]guardReply{list: ok(two), def: none, search: ok(oneIssue)}, false, "resolution = 10001"},
		{"default", map[string][]guardReply{list: ok(two), def: ok(`{"isLast":true,"values":[{"id":"10001"}]}`)}, false, "default resolution"},
		{"default unknown", map[string][]guardReply{list: ok(two), def: {{status: 404}}}, false, "cannot tell"},
		{"the only one", map[string][]guardReply{list: ok(`[{"id":"10001"}]`)}, false, "only resolution"},
		{"already gone", map[string][]guardReply{list: ok(`[{"id":"10000"}]`)}, false, ""},
	})
}
