package jira

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

var (
	_ resource.Resource                = &resolutionResource{}
	_ resource.ResourceWithImportState = &resolutionResource{}
)

// NewResolutionResource returns a new resolution resource.
func NewResolutionResource() resource.Resource {
	return &resolutionResource{}
}

type resolutionResource struct {
	client *atlassian.Client
}

type resolutionModel struct {
	ID          types.String `tfsdk:"id"`
	Name        types.String `tfsdk:"name"`
	Description types.String `tfsdk:"description"`
}

type resolutionAPIResponse struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

type resolutionWriteRequest struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

func (r *resolutionResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_jira_resolution"
}

func (r *resolutionResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages a Jira Cloud issue resolution. The provider refuses to destroy a resolution that an " +
			"issue uses, and the default resolution. Atlassian marks the API for this resource as experimental.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description: "The ID of the resolution.",
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				Description: "The name of the resolution. It must be unique and have at most 60 characters.",
				Required:    true,
				Validators:  []validator.String{stringvalidator.LengthBetween(1, 60)},
			},
			"description": schema.StringAttribute{
				Description: "The description of the resolution, with at most 255 characters.",
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString(""),
				Validators:  []validator.String{stringvalidator.LengthAtMost(255)},
			},
		},
	}
}

func (r *resolutionResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *resolutionResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan resolutionModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Jira answers a create with the ID alone.
	var created struct {
		ID string `json:"id"`
	}
	body := resolutionWriteRequest{Name: plan.Name.ValueString(), Description: plan.Description.ValueString()}
	if err := r.client.Post(ctx, "/rest/api/3/resolution", body, &created); err != nil {
		resp.Diagnostics.AddError("Error creating resolution", err.Error())
		return
	}
	if created.ID == "" {
		resp.Diagnostics.AddError("Error creating resolution", "Jira's answer has no resolution ID")
		return
	}

	plan.ID = types.StringValue(created.ID)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *resolutionResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state resolutionModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var live resolutionAPIResponse
	statusCode, err := r.client.GetWithStatus(ctx, resolutionPath(state.ID.ValueString()), &live)
	if err != nil {
		resp.Diagnostics.AddError("Error reading resolution", err.Error())
		return
	}
	if statusCode == http.StatusNotFound {
		resp.State.RemoveResource(ctx)
		return
	}

	state.Name = types.StringValue(live.Name)
	state.Description = types.StringValue(live.Description)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *resolutionResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state resolutionModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	body := resolutionWriteRequest{Name: plan.Name.ValueString(), Description: plan.Description.ValueString()}
	if err := r.client.Put(ctx, resolutionPath(state.ID.ValueString()), body, nil); err != nil {
		resp.Diagnostics.AddError("Error updating resolution", err.Error())
		return
	}

	plan.ID = state.ID
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *resolutionResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state resolutionModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.ID.ValueString()
	object := fmt.Sprintf("resolution %q", state.Name.ValueString())

	// Read them first: the issue search fails for a resolution that is already gone.
	var all []resolutionAPIResponse
	if err := r.client.Get(ctx, "/rest/api/3/resolution", &all); err != nil {
		resp.Diagnostics.Append(usageUnknown(object, err)...)
		return
	}
	found, replacement := false, ""
	for _, other := range all {
		if other.ID == id {
			found = true
		} else if replacement == "" {
			replacement = other.ID
		}
	}
	if !found {
		return
	}
	if replacement == "" {
		resp.Diagnostics.AddError("Error deleting resolution",
			"It is the only resolution, and Jira needs another one to replace it with.")
		return
	}

	isDefault, err := r.isDefault(ctx, id)
	if err != nil {
		resp.Diagnostics.Append(usageUnknown(object, err)...)
		return
	}
	if isDefault {
		resp.Diagnostics.Append(inUse(object, "It is the default resolution. Make another one the default first.")...)
		return
	}
	resp.Diagnostics.Append(refuseIfIssuesMatch(ctx, r.client, object, fmt.Sprintf("resolution = %s", id))...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Jira requires replaceWith even for a resolution that no issue has. The
	// checks above mean it moves nothing, so any other resolution will do.
	apiPath := fmt.Sprintf("%s?replaceWith=%s", resolutionPath(id), atlassian.QueryEscape(replacement))
	if err := deleteAndWait(ctx, r.client, apiPath); err != nil {
		resp.Diagnostics.AddError("Error deleting resolution", err.Error())
	}
}

func (r *resolutionResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// isDefault reports whether the resolution is Jira's default one.
func (r *resolutionResource) isDefault(ctx context.Context, id string) (bool, error) {
	pages, statusCode, err := r.client.GetAllPagesWithStatus(ctx, "/rest/api/3/resolution/search?onlyDefault=true")
	if err != nil {
		return false, err
	}
	if statusCode == http.StatusNotFound {
		return false, errors.New("the search for the default resolution answered 404")
	}
	for _, raw := range pages {
		var resolution resolutionAPIResponse
		if err := json.Unmarshal(raw, &resolution); err != nil {
			return false, fmt.Errorf("decoding a resolution: %w", err)
		}
		if resolution.ID == id {
			return true, nil
		}
	}
	return false, nil
}

func resolutionPath(id string) string {
	return fmt.Sprintf("/rest/api/3/resolution/%s", atlassian.PathEscape(id))
}
