package provider

import (
	"context"
	"net/http"

	"github.com/OpenRouterTeam/terraform-provider-openrouter/internal/sdk/models/operations"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const (
	shadowRuleName    = "_shadow_rule"
	shadowRulesName   = "_shadow_rules"
	shadowTargetsName = "_shadow_rule_targets"
	shadowReadAccess  = " Enterprise private beta. Requires an organization management key with `shadow_rules:read`, `private_endpoints:read` and `byok:read`."
)

type shadowRuleDataSource struct {
	routingClient
	name string
}

func NewShadowRuleDataSource() datasource.DataSource {
	return &shadowRuleDataSource{name: shadowRuleName}
}
func NewShadowRulesDataSource() datasource.DataSource {
	return &shadowRuleDataSource{name: shadowRulesName}
}
func NewShadowRuleTargetsDataSource() datasource.DataSource {
	return &shadowRuleDataSource{name: shadowTargetsName}
}

func (source *shadowRuleDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + source.name
}

func (source *shadowRuleDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	source.configure(req.ProviderData, &resp.Diagnostics)
}

func shadowList(description string, attrs map[string]schema.Attribute) schema.ListNestedAttribute {
	return schema.ListNestedAttribute{Computed: true, Description: description, NestedObject: schema.NestedAttributeObject{Attributes: attrs}}
}

func (source *shadowRuleDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	workspace := schema.StringAttribute{Required: true, Description: "Workspace UUID.", Validators: []validator.String{routingWorkspaceUUIDValidator}}
	rule := map[string]schema.Attribute{
		"id":                 schema.StringAttribute{Computed: true, Description: "Rule UUID."},
		"workspace_id":       schema.StringAttribute{Computed: true, Description: "Workspace UUID."},
		"source_model":       schema.StringAttribute{Computed: true, Description: "Model variant to match."},
		"target_model":       schema.StringAttribute{Computed: true, Description: "Model override, or null to use the source model."},
		"target_endpoint_id": schema.StringAttribute{Computed: true, Description: "Pinned endpoint UUID, if used."},
		"target_byok_key_id": schema.StringAttribute{Computed: true, Description: "Public BYOK key UUID, if used."},
		"sample_percent":     schema.Int64Attribute{Computed: true, Description: "Sampling percentage, or null for all matching traffic."},
		"enabled":            schema.BoolAttribute{Computed: true, Description: "Whether the rule is enabled."},
		"created_at":         schema.StringAttribute{Computed: true, Description: "Creation timestamp."},
		"updated_at":         schema.StringAttribute{Computed: true, Description: "Last update timestamp."},
	}
	switch source.name {
	case shadowRuleName:
		rule["id"] = schema.StringAttribute{Required: true, Description: "Rule UUID.", Validators: []validator.String{shadowIDValidator}}
		resp.Schema = schema.Schema{MarkdownDescription: "Reads one shadow rule by ID." + shadowReadAccess, Attributes: rule}
	case shadowRulesName:
		resp.Schema = schema.Schema{MarkdownDescription: "Lists shadow rules in a workspace." + shadowReadAccess, Attributes: map[string]schema.Attribute{
			"workspace_id": workspace,
			"rules":        shadowList("Shadow rules, oldest first.", rule),
		}}
	case shadowTargetsName:
		resp.Schema = schema.Schema{MarkdownDescription: "Lists private endpoints and BYOK keys. Specify a model to include public endpoints serving that variant." + shadowReadAccess, Attributes: map[string]schema.Attribute{
			"workspace_id": workspace,
			"model":        schema.StringAttribute{Optional: true, Description: "Exact model variant permaslug.", Validators: []validator.String{stringvalidator.LengthBetween(1, 256)}},
			"endpoints": shadowList("Candidate endpoints. Check ineligibility reasons before selecting one.", map[string]schema.Attribute{
				"id":                    schema.StringAttribute{Computed: true, Description: "Endpoint UUID."},
				"model":                 schema.StringAttribute{Computed: true, Description: "Model variant permaslug."},
				"provider_name":         schema.StringAttribute{Computed: true, Description: "Provider name."},
				"is_private":            schema.BoolAttribute{Computed: true, Description: "Whether this endpoint is private."},
				"is_draft":              schema.BoolAttribute{Computed: true, Description: "Whether this endpoint is a draft."},
				"quantization":          schema.StringAttribute{Computed: true, Description: "Endpoint quantization."},
				"service_tier":          schema.StringAttribute{Computed: true, Description: "Endpoint service tier."},
				"provider_region":       schema.StringAttribute{Computed: true, Description: "Provider region."},
				"ineligibility_reasons": schema.ListAttribute{Computed: true, ElementType: types.StringType, Description: "Reasons this endpoint cannot receive shadow traffic."},
			}),
			"byok_keys": shadowList("Candidate BYOK keys, without credentials.", map[string]schema.Attribute{
				"id":             schema.StringAttribute{Computed: true, Description: "Public key UUID."},
				"name":           schema.StringAttribute{Computed: true, Description: "Key name."},
				"allowed_models": schema.ListAttribute{Computed: true, ElementType: types.StringType, Description: "Models allowed by the key, or null if unrestricted."},
			}),
		}}
	}
}

func (source *shadowRuleDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var id types.String
	if source.name == shadowRuleName {
		resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("id"), &id)...)
		if !resp.Diagnostics.HasError() {
			source.readShadowRule(ctx, id.ValueString(), false, &resp.State, &resp.Diagnostics)
		}
		return
	}
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("workspace_id"), &id)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if source.name == shadowRulesName {
		result, err := source.client.ShadowRouting.List(ctx, operations.ListShadowRulesRequest{WorkspaceID: id.ValueString()})
		if err != nil {
			shadowCallError(ctx, err, &resp.Diagnostics)
			return
		}
		if result.StatusCode != http.StatusOK || result.ListShadowRulesResponse == nil {
			shadowStatusError(ctx, result.RawResponse, &resp.Diagnostics)
			return
		}
		setShadowState(ctx, &resp.State, map[string]any{"workspace_id": id.ValueString(), "rules": result.ListShadowRulesResponse.Data}, &resp.Diagnostics)
		return
	}
	var model types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("model"), &model)...)
	if resp.Diagnostics.HasError() {
		return
	}
	result, err := source.client.ShadowRouting.ListTargets(ctx, operations.ListShadowRuleTargetsRequest{WorkspaceID: id.ValueString(), Model: model.ValueStringPointer()})
	if err != nil {
		shadowCallError(ctx, err, &resp.Diagnostics)
		return
	}
	if result.StatusCode != http.StatusOK || result.ListShadowRuleTargetsResponse == nil {
		shadowStatusError(ctx, result.RawResponse, &resp.Diagnostics)
		return
	}
	targets := result.ListShadowRuleTargetsResponse.Data
	setShadowState(ctx, &resp.State, map[string]any{"workspace_id": id.ValueString(), "model": model.ValueStringPointer(), "endpoints": targets.Endpoints, "byok_keys": targets.ByokKeys}, &resp.Diagnostics)
}
