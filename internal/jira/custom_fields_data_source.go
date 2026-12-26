package jira

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

var _ datasource.DataSource = &customFieldsDataSource{}

// NewCustomFieldsDataSource returns a new data source that lists custom fields.
func NewCustomFieldsDataSource() datasource.DataSource {
	return &customFieldsDataSource{}
}

type customFieldsDataSource struct {
	client *atlassian.Client
}

type customFieldsDataSourceModel struct {
	Query  types.String           `tfsdk:"query"`
	Fields []customFieldListModel `tfsdk:"fields"`
}

type customFieldListModel struct {
	ID            types.String `tfsdk:"id"`
	Name          types.String `tfsdk:"name"`
	Description   types.String `tfsdk:"description"`
	Type          types.String `tfsdk:"type"`
	SearcherKey   types.String `tfsdk:"searcher_key"`
	IsLocked      types.Bool   `tfsdk:"is_locked"`
	ScreensCount  types.Int64  `tfsdk:"screens_count"`
	ContextsCount types.Int64  `tfsdk:"contexts_count"`
	LastUsed      types.String `tfsdk:"last_used"`
}

func (d *customFieldsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_jira_custom_fields"
}

func (d *customFieldsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Use this data source to list Jira Cloud custom fields and how each one is used, for example to " +
			"find fields to clean up. It leaves out fields in the trash.",
		Attributes: map[string]schema.Attribute{
			"query": schema.StringAttribute{
				Description: "Lists only the fields with this text in their name or description, in any case.",
				Optional:    true,
			},
			"fields": schema.ListNestedAttribute{
				Description: "The custom fields, in name order.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id": schema.StringAttribute{
							Description: "The ID of the custom field (e.g. customfield_10100).",
							Computed:    true,
						},
						"name": schema.StringAttribute{
							Description: "The name of the custom field.",
							Computed:    true,
						},
						"description": schema.StringAttribute{
							Description: "The description of the custom field.",
							Computed:    true,
						},
						"type": schema.StringAttribute{
							Description: "The type of the custom field.",
							Computed:    true,
						},
						"searcher_key": schema.StringAttribute{
							Description: "The searcher key of the custom field. Empty when it has no searcher.",
							Computed:    true,
						},
						"is_locked": schema.BoolAttribute{
							Description: "Whether Jira or an app locks the field. A locked field cannot be changed or deleted.",
							Computed:    true,
						},
						"screens_count": schema.Int64Attribute{
							Description: "The number of screens the field is on.",
							Computed:    true,
						},
						"contexts_count": schema.Int64Attribute{
							Description: "The number of contexts the field has.",
							Computed:    true,
						},
						"last_used": schema.StringAttribute{
							Description: "When the field's value in an issue last changed. Null when Jira has no date, " +
								"which does not prove that no issue has a value.",
							Computed: true,
						},
					},
				},
			},
		},
	}
}

func (d *customFieldsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

func (d *customFieldsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config customFieldsDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	apiPath := fmt.Sprintf("/rest/api/3/field/search?type=custom&orderBy=name&expand=%s",
		atlassian.QueryEscape(customFieldUsageExpand))
	if query := config.Query.ValueString(); query != "" {
		apiPath += "&query=" + atlassian.QueryEscape(query)
	}
	pages, err := d.client.GetAllPages(ctx, apiPath)
	if err != nil {
		resp.Diagnostics.AddError("Error reading custom fields", err.Error())
		return
	}

	config.Fields = make([]customFieldListModel, 0, len(pages))
	for _, raw := range pages {
		var f customFieldAPIResponse
		if err := json.Unmarshal(raw, &f); err != nil {
			resp.Diagnostics.AddError("Error reading custom fields", fmt.Sprintf("decoding a field: %s", err))
			return
		}
		item := customFieldListModel{
			ID:            types.StringValue(f.ID),
			Name:          types.StringValue(f.Name),
			Description:   types.StringValue(f.Description),
			Type:          types.StringValue(f.Schema.Custom),
			SearcherKey:   types.StringValue(f.SearcherKey),
			IsLocked:      types.BoolPointerValue(f.IsLocked),
			ScreensCount:  types.Int64PointerValue(f.ScreensCount),
			ContextsCount: types.Int64PointerValue(f.ContextsCount),
		}
		if f.LastUsed != nil && f.LastUsed.Value != "" {
			item.LastUsed = types.StringValue(f.LastUsed.Value)
		}
		config.Fields = append(config.Fields, item)
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
}
