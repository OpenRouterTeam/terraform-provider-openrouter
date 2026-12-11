package provider

import (
	"context"
	"encoding/json"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

var routingWorkspaceValidator = stringvalidator.RegexMatches(regexp.MustCompile(`^[a-zA-Z0-9_-]+$`), "Use a workspace UUID or slug.")
var routingWorkspaceUUIDValidator = stringvalidator.RegexMatches(regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`), "Use a canonical lowercase workspace UUID.")

const (
	routingWorkspaceDescription = "Workspace UUID or slug. Use the UUID to keep the configuration bound to the same workspace if its slug changes."
	routingDefaultDescription   = "Ordered provider list used when no per-model list matches. Use either `provider` and `type`, or `split`, for each entry. A split needs at least two members and shares that total 100. Each list allows up to eight routes, counting each split member separately."
	routingModelsDescription    = "Provider lists keyed by model permaslug. Set `entries` for each model. The entries use the same format and limits as `default`. An update replaces the entire map."
	routingOverridesDescription = "Rules for client routing overrides. `default_action` is `ignore` or `reject`. The `fields` map can set `allow`, `ignore`, or `reject` for individual routing fields (for example, `provider.order`)."
	routingProblemsDescription  = "Catalog warnings about providers or models that OpenRouter cannot currently route. Each warning includes a code and the affected list. It may include a provider entry or model ID."
)

var routingSplitType = types.ObjectType{AttrTypes: map[string]attr.Type{
	"provider": types.StringType, "type": types.StringType, "share": types.Int64Type,
}}

var routingEntriesType = types.ListType{ElemType: types.ObjectType{AttrTypes: map[string]attr.Type{
	"provider": types.StringType, "type": types.StringType,
	"split": types.ListType{ElemType: routingSplitType},
}}}

var routingModelsType = types.MapType{ElemType: types.ObjectType{AttrTypes: map[string]attr.Type{"entries": routingEntriesType}}}
var routingOverridesType = types.ObjectType{AttrTypes: map[string]attr.Type{
	"default_action": types.StringType, "fields": types.MapType{ElemType: types.StringType},
}}

var routingProblemType = types.ObjectType{AttrTypes: map[string]attr.Type{
	"code": types.StringType, "model": types.StringType,
	"list":  types.ObjectType{AttrTypes: map[string]attr.Type{"level": types.StringType, "key": types.StringType}},
	"entry": types.ObjectType{AttrTypes: map[string]attr.Type{"provider": types.StringType, "type": types.StringType}},
}}

func routingResourceSchema() schema.Schema {
	providerValidators := []validator.String{
		stringvalidator.LengthBetween(1, 128),
		stringvalidator.RegexMatches(regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*(/(org|user)_[a-z0-9]+)?$`), "Use a valid provider slug."),
	}
	routeTypes := []validator.String{stringvalidator.OneOf("public", "byok", "onprem")}
	splitAttrs := map[string]schema.Attribute{
		"provider": schema.StringAttribute{Required: true, Description: "Provider slug.", Validators: providerValidators},
		"type":     schema.StringAttribute{Required: true, MarkdownDescription: "Route type: `public`, `byok`, or `onprem`.", Validators: routeTypes},
		"share":    schema.Int64Attribute{Required: true, Description: "Percentage of traffic to send to this member. Use an integer from 1 to 99."},
	}
	entries := schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
		"provider": schema.StringAttribute{Optional: true, Description: "Provider slug for a single route.", Validators: providerValidators},
		"type":     schema.StringAttribute{Optional: true, MarkdownDescription: "Route type for a single route: `public`, `byok`, or `onprem`.", Validators: routeTypes},
		"split": schema.ListNestedAttribute{
			Optional: true, Description: "Traffic split members in order.",
			NestedObject: schema.NestedAttributeObject{Attributes: splitAttrs},
		},
	}}
	return schema.Schema{
		MarkdownDescription: "Manages provider routing for one workspace. This enterprise private beta feature requires a management key.\n\n" +
			"Set at least one of `default`, `models`, or `request_overrides`. To clear a section, remove it from configuration or set it to `null`. An update sends only changed sections.\n\n" +
			"To manage an existing configuration, import it by workspace UUID. Use one Terraform resource per workspace across all states. Review the plan after changes in the dashboard or API. Terraform can overwrite those changes.\n\n" +
			"Avoid concurrent dashboard or API writes when creating a configuration. The API uses an upsert and has no create-only condition. A configuration created by another client after Terraform checks for it can be overwritten.\n\n" +
			"If another tool manages `request_overrides`, omit the attribute and set `lifecycle { ignore_changes = [request_overrides] }`. This protects the rules during updates. Without `ignore_changes`, leaving the attribute out plans to clear rules that already exist.\n\n" +
			"Deleting the resource deletes the entire configuration, including `request_overrides` even if you ignore changes to it. The API blocks deletion on restricted (HIPAA) workspaces with override rules. To stop managing a configuration without deleting it, use a Terraform `removed` block with `lifecycle { destroy = false }`. Use the workspace dashboard to clear provider lists separately if needed.",
		Attributes: map[string]schema.Attribute{
			"workspace_id": schema.StringAttribute{
				Required: true, MarkdownDescription: "Canonical lowercase workspace UUID. Changing the UUID replaces the resource.",
				Validators: []validator.String{routingWorkspaceUUIDValidator}, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"default": schema.ListNestedAttribute{
				Optional: true, MarkdownDescription: routingDefaultDescription,
				Validators:   []validator.List{listvalidator.SizeBetween(1, 8), routingEntriesValidator{}},
				NestedObject: entries,
			},
			"models": schema.MapNestedAttribute{
				Optional: true, MarkdownDescription: routingModelsDescription,
				Validators: []validator.Map{mapvalidator.SizeAtLeast(1)},
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"entries": schema.ListNestedAttribute{
						Required: true, Description: "Ordered provider list for the model.", NestedObject: entries,
						Validators: []validator.List{listvalidator.SizeBetween(1, 8), routingEntriesValidator{}},
					},
				}},
			},
			"request_overrides": schema.SingleNestedAttribute{
				Optional: true, MarkdownDescription: routingOverridesDescription,
				Attributes: map[string]schema.Attribute{
					"default_action": schema.StringAttribute{
						Required: true, Description: "Action for any routing field not listed in `fields`.",
						Validators: []validator.String{stringvalidator.OneOf("ignore", "reject")},
					},
					"fields": schema.MapAttribute{
						Required: true, ElementType: types.StringType, Description: "Actions by routing field. Use an empty map to apply `default_action` to every field.",
						Validators: []validator.Map{
							mapvalidator.KeysAre(stringvalidator.OneOf("provider.allow_fallbacks", "provider.ignore", "provider.only", "provider.order", "provider.sort")),
							mapvalidator.ValueStringsAre(stringvalidator.OneOf("allow", "ignore", "reject")),
						},
					},
				},
			},
			"id":                 schema.StringAttribute{Computed: true, Description: "Routing configuration ID."},
			"created_at":         schema.StringAttribute{Computed: true, Description: "Time when the API created the configuration (RFC 3339)."},
			"updated_at":         schema.StringAttribute{Computed: true, Description: "Time of the last update (RFC 3339)."},
			"problems":           schema.ListAttribute{Computed: true, ElementType: routingProblemType, MarkdownDescription: routingProblemsDescription},
			"problems_truncated": schema.BoolAttribute{Computed: true, Description: "Whether the API omitted additional `model_not_served` warnings."},
		},
	}
}

// Terraform uses an entries attribute so it can describe optional fields on the
// list elements. The API uses a bare list as each per-model map value.
func routingRowFromAPI(row any, unsetModelsAsNull bool, diags *diag.Diagnostics) map[string]json.RawMessage {
	var result map[string]json.RawMessage
	var models map[string]json.RawMessage
	encoded, err := json.Marshal(row)
	if err == nil {
		err = json.Unmarshal(encoded, &result)
	}
	if err == nil {
		err = json.Unmarshal(result["models"], &models)
	}
	if err == nil && len(models) == 0 && unsetModelsAsNull {
		result["models"] = json.RawMessage("null") // Match an omitted models attribute on the resource.
	} else if err == nil {
		wrapped := make(map[string]map[string]json.RawMessage, len(models))
		for model, entries := range models {
			wrapped[model] = map[string]json.RawMessage{"entries": entries}
		}
		result["models"], err = json.Marshal(wrapped)
	}
	if err != nil {
		diags.AddError("Invalid provider routing response", err.Error())
	}
	return result
}

// The generated SDK marshals the route and warning unions to their API shape.
// Terraform's object decoder supplies typed nulls for fields absent from a variant.
func routingValueFromAPI(ctx context.Context, typ attr.Type, data any, diags *diag.Diagnostics) attr.Value {
	if diags.HasError() {
		return nil
	}
	encoded, err := json.Marshal(data)
	if err == nil {
		var value tftypes.Value
		value, err = tftypes.ValueFromJSON(encoded, typ.TerraformType(ctx))
		if err == nil {
			var result attr.Value
			result, err = typ.ValueFromTerraform(ctx, value)
			if err == nil {
				return result
			}
		}
	}
	diags.AddError("Invalid provider routing response", err.Error())
	return nil
}
