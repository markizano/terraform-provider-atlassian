package jira

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

var (
	_ resource.Resource                = &customFieldResource{}
	_ resource.ResourceWithImportState = &customFieldResource{}
)

// NewCustomFieldResource returns a new custom field resource.
func NewCustomFieldResource() resource.Resource {
	return &customFieldResource{}
}

type customFieldResource struct {
	client *atlassian.Client
}

type customFieldResourceModel struct {
	ID          types.String `tfsdk:"id"`
	Name        types.String `tfsdk:"name"`
	Description types.String `tfsdk:"description"`
	Type        types.String `tfsdk:"type"`
	SearcherKey types.String `tfsdk:"searcher_key"`
}

// customFieldAPIResponse represents a single field from the GET /rest/api/3/field list.
type customFieldAPIResponse struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Custom      bool   `json:"custom"`
	Description string `json:"description"`
	SearcherKey string `json:"searcherKey"`
	Schema      struct {
		Type     string `json:"type"`
		Custom   string `json:"custom"`
		CustomID int64  `json:"customId"`
	} `json:"schema"`

	// Jira returns these only when a field search expands them.
	IsLocked      *bool  `json:"isLocked"`
	ScreensCount  *int64 `json:"screensCount"`
	ContextsCount *int64 `json:"contextsCount"`
	LastUsed      *struct {
		Type  string `json:"type"`
		Value string `json:"value"`
	} `json:"lastUsed"`
}

// customFieldUsageExpand is the expand parameter for a field search that needs
// to know how a field is used.
const customFieldUsageExpand = "searcherKey,isLocked,screensCount,contextsCount,lastUsed"

// customFieldCreateRequest represents the POST request body for creating a custom field.
type customFieldCreateRequest struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Type        string `json:"type"`
	SearcherKey string `json:"searcherKey,omitempty"`
}

// customFieldUpdateRequest represents the PUT request body for updating a custom field.
type customFieldUpdateRequest struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

func (r *customFieldResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_jira_custom_field"
}

func (r *customFieldResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages a Jira Cloud custom field. Destroying it moves the field to Jira's trash, where a " +
			"Jira administrator can restore it. The provider refuses to destroy a field that is locked, is on a " +
			"screen, or has a value in any issue.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description: "The ID of the custom field (e.g. customfield_10100).",
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				Description: "The name of the custom field.",
				Required:    true,
			},
			"description": schema.StringAttribute{
				Description: "The description of the custom field.",
				Optional:    true,
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"type": schema.StringAttribute{
				Description: "The type of the custom field (e.g. com.atlassian.jira.plugin.system.customfieldtypes:textfield). Changing this forces recreation.",
				Required:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"searcher_key": schema.StringAttribute{
				Description: "The searcher key for the custom field (e.g. com.atlassian.jira.plugin.system.customfieldtypes:textsearcher). Changing this forces recreation.",
				Optional:    true,
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
					stringplanmodifier.RequiresReplace(),
				},
			},
		},
	}
}

func (r *customFieldResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *customFieldResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan customFieldResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	body := customFieldCreateRequest{
		Name:        plan.Name.ValueString(),
		Description: plan.Description.ValueString(),
		Type:        plan.Type.ValueString(),
	}
	if !plan.SearcherKey.IsNull() && !plan.SearcherKey.IsUnknown() {
		body.SearcherKey = plan.SearcherKey.ValueString()
	}

	var result customFieldAPIResponse
	err := r.client.Post(ctx, "/rest/api/3/field", body, &result)
	if err != nil {
		resp.Diagnostics.AddError("Error creating custom field", err.Error())
		return
	}

	// Server-generated: ID always comes from response.
	plan.ID = types.StringValue(result.ID)

	// SearcherKey: use response value if plan was unknown/null.
	if plan.SearcherKey.IsNull() || plan.SearcherKey.IsUnknown() {
		plan.SearcherKey = types.StringValue(result.SearcherKey)
	}

	// Description: use response value if plan was unknown/null (not explicitly set in config).
	if plan.Description.IsNull() || plan.Description.IsUnknown() {
		plan.Description = types.StringValue(result.Description)
	}

	// Name, Type are preserved from the plan (user intent).

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *customFieldResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state customFieldResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	field, statusCode, err := r.findFieldByID(ctx, state.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Error reading custom field", err.Error())
		return
	}

	if statusCode == http.StatusNotFound {
		resp.State.RemoveResource(ctx)
		return
	}

	state.ID = types.StringValue(field.ID)
	state.Name = types.StringValue(field.Name)
	state.Description = types.StringValue(field.Description)
	state.Type = types.StringValue(field.Schema.Custom)
	state.SearcherKey = types.StringValue(field.SearcherKey)

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *customFieldResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan customFieldResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var state customFieldResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	body := customFieldUpdateRequest{
		Name:        plan.Name.ValueString(),
		Description: plan.Description.ValueString(),
	}

	apiPath := fmt.Sprintf("/rest/api/3/field/%s", atlassian.PathEscape(state.ID.ValueString()))
	err := r.client.Put(ctx, apiPath, body, nil)
	if err != nil {
		resp.Diagnostics.AddError("Error updating custom field", err.Error())
		return
	}

	// ID, Type, SearcherKey are carried forward (unchanged on update).
	// Name, Description are preserved from the plan (user intent).

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *customFieldResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state customFieldResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.ID.ValueString()
	object := fmt.Sprintf("custom field %q (%s)", state.Name.ValueString(), id)
	field, statusCode, err := r.searchField(ctx, id, customFieldUsageExpand)
	if err != nil {
		resp.Diagnostics.Append(usageUnknown(object, err)...)
		return
	}
	// Already deleted or in the trash: the search leaves both out.
	if statusCode == http.StatusNotFound {
		return
	}
	resp.Diagnostics.Append(r.refuseIfFieldInUse(ctx, object, field)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// DELETE /rest/api/3/field/{id} erases the field and its values for good.
	// The trash is recoverable, and is where Jira's own admin pages put a field.
	apiPath := fmt.Sprintf("/rest/api/3/field/%s/trash", atlassian.PathEscape(id))
	if _, err := r.client.PostWithStatus(ctx, apiPath, struct{}{}, nil); err != nil {
		resp.Diagnostics.AddError("Error moving custom field to the trash", err.Error())
	}
}

// refuseIfFieldInUse returns an error when the field is locked, is on a screen,
// or holds a value in any issue, or when Jira does not say.
func (r *customFieldResource) refuseIfFieldInUse(ctx context.Context, object string, field *customFieldAPIResponse) diag.Diagnostics {
	if field.IsLocked == nil || field.ScreensCount == nil {
		return usageUnknown(object, errors.New("the answer from Jira does not say whether the field is locked or on a screen"))
	}
	if *field.IsLocked {
		return inUse(object, "Jira or an app locks it, so it cannot be deleted.")
	}
	if *field.ScreensCount > 0 {
		return inUse(object, fmt.Sprintf("It is on %d screen(s). Remove it from them first.", *field.ScreensCount))
	}

	// JQL can only search a field that has a searcher.
	if field.SearcherKey != "" && field.Schema.CustomID != 0 {
		return refuseIfIssuesMatch(ctx, r.client, object, fmt.Sprintf("cf[%d] is not EMPTY", field.Schema.CustomID))
	}
	switch {
	case field.LastUsed == nil || field.LastUsed.Type == "NOT_TRACKED":
		return usageUnknown(object, errors.New("the field has no searcher, and Jira does not track when it was last used"))
	case field.LastUsed.Value != "":
		return inUse(object, fmt.Sprintf("Its value in an issue last changed on %s, and it has no searcher, "+
			"so the provider cannot check whether issues still hold values.", field.LastUsed.Value))
	}
	return nil
}

func (r *customFieldResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	// Import by field ID (e.g. customfield_10100).
	fieldID := req.ID

	field, statusCode, err := r.findFieldByID(ctx, fieldID)
	if err != nil {
		resp.Diagnostics.AddError("Error importing custom field", err.Error())
		return
	}

	if statusCode == http.StatusNotFound {
		resp.Diagnostics.AddError(
			"Custom field not found",
			fmt.Sprintf("No custom field found with ID %q", fieldID),
		)
		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), field.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("name"), field.Name)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("description"), field.Description)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("type"), field.Schema.Custom)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("searcher_key"), field.SearcherKey)...)
}

// findFieldByID fetches all fields and finds the custom field matching the given ID.
// Returns (nil, 404, nil) if no matching custom field is found.
func (r *customFieldResource) findFieldByID(ctx context.Context, fieldID string) (*customFieldAPIResponse, int, error) {
	// Jira returns searcherKey as null unless it is expanded. An empty searcher_key in state
	// differs from the configured one, and searcher_key forces replacement.
	return r.searchField(ctx, fieldID, "searcherKey")
}

// searchField reads one field with the given expand parameter. It uses
// GET /rest/api/3/field/search?id={id}, which is not cached (unlike GET /rest/api/3/field).
// Returns (nil, 404, nil) if Jira finds no such field.
func (r *customFieldResource) searchField(ctx context.Context, fieldID, expand string) (*customFieldAPIResponse, int, error) {
	searchPath := fmt.Sprintf("/rest/api/3/field/search?id=%s&expand=%s",
		atlassian.QueryEscape(fieldID), atlassian.QueryEscape(expand))
	var searchResp struct {
		Values []customFieldAPIResponse `json:"values"`
	}
	if err := r.client.Get(ctx, searchPath, &searchResp); err != nil {
		return nil, 0, err
	}

	if len(searchResp.Values) == 0 {
		return nil, http.StatusNotFound, nil
	}

	return &searchResp.Values[0], http.StatusOK, nil
}
