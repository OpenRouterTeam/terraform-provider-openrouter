package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type providerRoutingConfigDataSource struct {
	routingClient
	list bool
}

var _ datasource.DataSourceWithConfigure = (*providerRoutingConfigDataSource)(nil)

func NewProviderRoutingConfigDataSource() datasource.DataSource {
	return &providerRoutingConfigDataSource{}
}
func NewProviderRoutingConfigsDataSource() datasource.DataSource {
	return &providerRoutingConfigDataSource{list: true}
}

func (d *providerRoutingConfigDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + routingConfigName
	if d.list {
		resp.TypeName += "s"
	}
}

func (d *providerRoutingConfigDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	attrs := map[string]schema.Attribute{
		"workspace_id":      schema.StringAttribute{Computed: true, Description: "Workspace UUID."},
		"id":                schema.StringAttribute{Computed: true, Description: "Routing configuration ID."},
		"created_at":        schema.StringAttribute{Computed: true, Description: "Time when the API created the configuration (RFC 3339)."},
		"updated_at":        schema.StringAttribute{Computed: true, Description: "Time of the last update (RFC 3339)."},
		"default":           schema.ListAttribute{Computed: true, ElementType: routingEntriesType.ElemType, MarkdownDescription: routingDefaultDescription},
		"models":            schema.MapAttribute{Computed: true, ElementType: routingModelsType.ElemType, MarkdownDescription: routingModelsDescription + " The data source returns an empty map when the workspace has no model lists."},
		"request_overrides": schema.ObjectAttribute{Computed: true, AttributeTypes: routingOverridesType.AttrTypes, MarkdownDescription: routingOverridesDescription},
	}
	if d.list {
		resp.Schema = schema.Schema{
			Description: "Lists the workspace routing configurations that the management key can read. This feature is in enterprise private beta.",
			Attributes: map[string]schema.Attribute{
				"data": schema.ListNestedAttribute{
					Computed: true, Description: "Saved routing configurations. The list does not include catalog warnings.",
					NestedObject: schema.NestedAttributeObject{Attributes: attrs},
				},
			},
		}
		return
	}
	attrs["workspace_id"] = schema.StringAttribute{Required: true, MarkdownDescription: routingWorkspaceDescription, Validators: []validator.String{routingWorkspaceValidator}}
	attrs["problems"] = schema.ListAttribute{Computed: true, ElementType: routingProblemType, MarkdownDescription: routingProblemsDescription}
	attrs["problems_truncated"] = schema.BoolAttribute{Computed: true, Description: "Whether the API omitted additional `model_not_served` warnings."}
	resp.Schema = schema.Schema{
		Description: "Reads the routing configuration and catalog warnings for one workspace. This enterprise private beta feature requires a management key.",
		Attributes:  attrs,
	}
}

func (d *providerRoutingConfigDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.configure(req.ProviderData, &resp.Diagnostics)
}

func (d *providerRoutingConfigDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if d.list {
		d.readList(ctx, resp)
		return
	}
	var workspace types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("workspace_id"), &workspace)...)
	if resp.Diagnostics.HasError() {
		return
	}
	cfg := d.get(ctx, workspace.ValueString(), &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if cfg == nil {
		routingStatusError("read", http.StatusNotFound, fmt.Sprintf("No provider routing configuration found for workspace %q.", workspace.ValueString()), &resp.Diagnostics)
		return
	}
	cfg.WorkspaceID = workspace.ValueString()
	value := routingValueFromAPI(ctx, resp.State.Schema.Type(), routingRowFromAPI(cfg, false, &resp.Diagnostics), &resp.Diagnostics)
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, value)...)
	}
}

func (d *providerRoutingConfigDataSource) readList(ctx context.Context, resp *datasource.ReadResponse) {
	res, err := d.client.ProviderRouting.List(ctx)
	if err != nil {
		routingCallError(ctx, "list", err, &resp.Diagnostics)
		return
	}
	if res.StatusCode != http.StatusOK || res.ListProviderRoutingConfigsResponse == nil {
		routingStatusError("list", res.StatusCode, apiErrorMessageWithForbidden(res.RawResponse, nil, res.ForbiddenResponse, res.NotFoundResponse, res.UnauthorizedResponse, res.InternalServerResponse), &resp.Diagnostics)
		return
	}
	configs := res.ListProviderRoutingConfigsResponse.Data
	rows := make([]map[string]json.RawMessage, 0, len(configs))
	for _, cfg := range configs {
		rows = append(rows, routingRowFromAPI(cfg, false, &resp.Diagnostics))
	}
	value := routingValueFromAPI(ctx, resp.State.Schema.Type(), map[string]any{"data": rows}, &resp.Diagnostics)
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, value)...)
	}
}
