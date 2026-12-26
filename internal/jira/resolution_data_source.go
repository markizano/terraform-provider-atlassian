package jira

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

var _ datasource.DataSource = &resolutionDataSource{}

// NewResolutionDataSource returns a new resolution data source.
func NewResolutionDataSource() datasource.DataSource {
	return &resolutionDataSource{}
}

type resolutionDataSource struct {
	client *atlassian.Client
}

func (d *resolutionDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_jira_resolution"
}

func (d *resolutionDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Use this data source to look up a Jira Cloud issue resolution by name.",
		Attributes: map[string]schema.Attribute{
			"name": schema.StringAttribute{
				Description: "The name of the resolution to look up.",
				Required:    true,
			},
			"id": schema.StringAttribute{
				Description: "The ID of the resolution.",
				Computed:    true,
			},
			"description": schema.StringAttribute{
				Description: "The description of the resolution.",
				Computed:    true,
			},
		},
	}
}

func (d *resolutionDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}

	client, ok := req.ProviderData.(*atlassian.Client)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Data Source Configure Type",
			fmt.Sprintf("Expected *atlassian.Client, got: %T", req.ProviderData),
		)
		return
	}

	d.client = client
}

func (d *resolutionDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config resolutionModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var all []resolutionAPIResponse
	if err := d.client.Get(ctx, "/rest/api/3/resolution", &all); err != nil {
		resp.Diagnostics.AddError("Error reading resolutions", err.Error())
		return
	}
	for _, r := range all {
		if r.Name == config.Name.ValueString() {
			config.ID = types.StringValue(r.ID)
			config.Description = types.StringValue(r.Description)
			resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
			return
		}
	}

	resp.Diagnostics.AddError(
		"Resolution not found",
		fmt.Sprintf("No resolution found with name %q", config.Name.ValueString()),
	)
}
