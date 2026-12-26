package jira

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

var (
	_ resource.Resource                = &priorityResource{}
	_ resource.ResourceWithImportState = &priorityResource{}

	hexColor = regexp.MustCompile(`^#([0-9A-Fa-f]{3}|[0-9A-Fa-f]{6})$`)
)

// NewPriorityResource returns a new priority resource.
func NewPriorityResource() resource.Resource {
	return &priorityResource{}
}

type priorityResource struct {
	client *atlassian.Client
}

type priorityResourceModel struct {
	ID          types.String `tfsdk:"id"`
	Name        types.String `tfsdk:"name"`
	Description types.String `tfsdk:"description"`
	StatusColor types.String `tfsdk:"status_color"`
	AvatarID    types.Int64  `tfsdk:"avatar_id"`
}

type priorityAPIResponse struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	StatusColor string `json:"statusColor"`
	AvatarID    *int64 `json:"avatarId"`
	IsDefault   bool   `json:"isDefault"`
}

// priorityWriteRequest is the body of both the create and the update. It leaves
// out iconUrl, which Atlassian replaced with avatarId in March 2025.
type priorityWriteRequest struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	StatusColor string `json:"statusColor"`
	AvatarID    *int64 `json:"avatarId,omitempty"`
}

func (r *priorityResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_jira_priority"
}

func (r *priorityResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages a Jira Cloud issue priority. The provider refuses to destroy a priority that an " +
			"issue uses, and the default priority.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description: "The ID of the priority.",
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				Description: "The name of the priority. It must be unique and have at most 60 characters.",
				Required:    true,
				Validators:  []validator.String{stringvalidator.LengthBetween(1, 60)},
			},
			"description": schema.StringAttribute{
				Description: "The description of the priority, with at most 255 characters.",
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString(""),
				Validators:  []validator.String{stringvalidator.LengthAtMost(255)},
			},
			"status_color": schema.StringAttribute{
				Description: "The color of the priority, as a 3-digit or 6-digit hexadecimal code such as `#FF5630`.",
				Required:    true,
				Validators: []validator.String{
					stringvalidator.RegexMatches(hexColor, "must be a hexadecimal color such as #FF5630"),
				},
			},
			"avatar_id": schema.Int64Attribute{
				Description: "The ID of the priority's icon. Left out, a new priority gets the first of Jira's built-in " +
					"priority icons. To reuse another priority's icon, read its `avatar_id` with the " +
					"`atlassian_jira_priority` data source.",
				Optional: true,
				Computed: true,
				PlanModifiers: []planmodifier.Int64{
					int64planmodifier.UseStateForUnknown(),
				},
			},
		},
	}
}

func (r *priorityResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}

	client, ok := req.ProviderData.(*atlassian.Client)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Resource Configure Type",
			fmt.Sprintf("Expected *atlassian.Client, got: %T", req.ProviderData),
		)
		return
	}

	r.client = client
}

func (r *priorityResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan priorityResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if plan.AvatarID.IsUnknown() {
		avatarID, err := r.firstSystemAvatar(ctx)
		if err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("avatar_id"), "Error choosing an icon for the priority",
				fmt.Sprintf("Nothing was created. Set avatar_id to choose the icon yourself. %s", err))
			return
		}
		plan.AvatarID = types.Int64Value(avatarID)
	}

	// Jira answers a create with the ID alone.
	var created struct {
		ID string `json:"id"`
	}
	if err := r.client.Post(ctx, "/rest/api/3/priority", priorityWriteBody(plan), &created); err != nil {
		resp.Diagnostics.AddError("Error creating priority", err.Error())
		return
	}
	if created.ID == "" {
		resp.Diagnostics.AddError("Error creating priority", "Jira's answer has no priority ID")
		return
	}

	plan.ID = types.StringValue(created.ID)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// firstSystemAvatar returns the ID of the first of Jira's built-in priority
// icons. Jira's create needs an icon, and its IDs differ from site to site.
func (r *priorityResource) firstSystemAvatar(ctx context.Context) (int64, error) {
	var avatars struct {
		System []struct {
			ID string `json:"id"`
		} `json:"system"`
	}
	if err := r.client.Get(ctx, "/rest/api/3/avatar/priority/system", &avatars); err != nil {
		return 0, err
	}
	if len(avatars.System) == 0 {
		return 0, errors.New("the site lists no built-in priority icons")
	}
	id, err := strconv.ParseInt(avatars.System[0].ID, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("reading the icon's ID: %w", err)
	}
	return id, nil
}

func (r *priorityResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state priorityResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	live, found, err := readPriority(ctx, r.client, state.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Error reading priority", err.Error())
		return
	}
	if !found {
		resp.State.RemoveResource(ctx)
		return
	}

	state.Name = types.StringValue(live.Name)
	state.Description = types.StringValue(live.Description)
	// The same color in another case is not a change.
	if !strings.EqualFold(state.StatusColor.ValueString(), live.StatusColor) {
		state.StatusColor = types.StringValue(live.StatusColor)
	}
	// Jira leaves the avatar out for a priority that still has an icon URL.
	if live.AvatarID != nil {
		state.AvatarID = types.Int64PointerValue(live.AvatarID)
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *priorityResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state priorityResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	apiPath := fmt.Sprintf("/rest/api/3/priority/%s", atlassian.PathEscape(state.ID.ValueString()))
	if err := r.client.Put(ctx, apiPath, priorityWriteBody(plan), nil); err != nil {
		resp.Diagnostics.AddError("Error updating priority", err.Error())
		return
	}

	plan.ID = state.ID
	if plan.AvatarID.IsUnknown() {
		plan.AvatarID = state.AvatarID
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *priorityResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state priorityResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.ID.ValueString()
	object := fmt.Sprintf("priority %q", state.Name.ValueString())

	// Read it first: the issue search fails for a priority that is already gone.
	live, found, err := readPriority(ctx, r.client, id)
	if err != nil {
		resp.Diagnostics.Append(usageUnknown(object, err)...)
		return
	}
	if !found {
		return
	}
	if live.IsDefault {
		resp.Diagnostics.Append(inUse(object, "It is the default priority. Make another one the default first.")...)
		return
	}
	resp.Diagnostics.Append(refuseIfIssuesMatch(ctx, r.client, object, fmt.Sprintf("priority = %s", id))...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := deleteAndWait(ctx, r.client, fmt.Sprintf("/rest/api/3/priority/%s", atlassian.PathEscape(id))); err != nil {
		resp.Diagnostics.AddError("Error deleting priority", err.Error())
	}
}

func (r *priorityResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func priorityWriteBody(plan priorityResourceModel) priorityWriteRequest {
	return priorityWriteRequest{
		Name:        plan.Name.ValueString(),
		Description: plan.Description.ValueString(),
		StatusColor: plan.StatusColor.ValueString(),
		// Nil for a null or unknown value, which leaves it out of the request.
		AvatarID: knownInt64(plan.AvatarID),
	}
}

// knownInt64 returns the value, or nil when it is null or unknown.
func knownInt64(v types.Int64) *int64 {
	if v.IsNull() || v.IsUnknown() {
		return nil
	}
	return v.ValueInt64Pointer()
}

// readPriority reads one priority. It reports false when Jira has none with the ID.
func readPriority(ctx context.Context, client *atlassian.Client, id string) (priorityAPIResponse, bool, error) {
	var live priorityAPIResponse
	statusCode, err := client.GetWithStatus(ctx, fmt.Sprintf("/rest/api/3/priority/%s", atlassian.PathEscape(id)), &live)
	if err != nil {
		return priorityAPIResponse{}, false, err
	}
	return live, statusCode != http.StatusNotFound, nil
}
