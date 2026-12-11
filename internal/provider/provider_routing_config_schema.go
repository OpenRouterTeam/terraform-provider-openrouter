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
	routingWorkspaceDescription = "Workspace UUID or slug. Use the UUID if the slug can change."
	routingDefaultDescription   = "OpenRouter uses this ordered list when the model has no list of its own."
	routingModelsDescription    = "Lists by model permaslug, the model's permanent API identifier. Each model has an `entries` list."
	routingOverridesDescription = "Rules for routing options that clients send with a request, such as `provider.order`."
	routingProblemsDescription  = "Warnings about providers or models that OpenRouter cannot route. Each warning identifies a list and provides a warning code. Some warnings also identify a provider or model."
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
		MarkdownDescription: "Manages provider routing for one workspace. This enterprise private beta feature requires a management key. Traffic splits require separate access for the workspace.\n\n" +
			"**Configure routing.** Set one or more of `default`, `models`, and `request_overrides`. Terraform sends only the sections that change. To clear a section, omit it from the Terraform configuration or set it to `null`. At least one section must remain.\n\n" +
			"**Manage an existing configuration.** Import it by workspace UUID. Use one Terraform resource per workspace, even if you use multiple Terraform states. Review the plan after dashboard or API changes. Terraform can overwrite those changes.\n\n" +
			"**Create a configuration.** Make sure no other tool writes the configuration during creation. The API uses the same request to create or update a configuration. Terraform checks whether a configuration exists before it writes. Another tool can create a configuration between those two requests, and Terraform can then overwrite it.\n\n" +
			"**Keep overrides under separate control.** If another tool manages `request_overrides`, omit it. Add `lifecycle { ignore_changes = [request_overrides] }` to preserve those rules during Terraform updates. If you omit the attribute without `ignore_changes`, Terraform plans to clear any existing rules.\n\n" +
			"**Check access errors.** If the API returns `403` during refresh or destroy, Terraform keeps the resource in state. Check the management key and the workspace's access to the private beta.\n\n" +
			"**Delete or stop managing a configuration.** Terraform deletes all sections when it destroys this resource. This includes overrides that `ignore_changes` protects during updates. The API blocks deletion if a restricted (HIPAA) workspace has override rules. To stop managing the configuration and keep it in OpenRouter, use a Terraform `removed` block with `lifecycle { destroy = false }`. Clear provider lists in the workspace dashboard if needed.",
		Attributes: map[string]schema.Attribute{
			"workspace_id": schema.StringAttribute{
				Required: true, MarkdownDescription: "Workspace UUID in lowercase with hyphens. If you change the UUID, Terraform replaces the resource.",
				Validators: []validator.String{routingWorkspaceUUIDValidator}, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"default": schema.ListNestedAttribute{
				Optional: true, MarkdownDescription: routingDefaultDescription + " Set `provider` and `type` for one route. Set `split` for a traffic split. A split needs at least two members. Their shares must total 100. Each list can contain up to eight routes. Each split member counts as one route.",
				Validators:   []validator.List{listvalidator.SizeBetween(1, 8), routingEntriesValidator{}},
				NestedObject: entries,
			},
			"models": schema.MapNestedAttribute{
				Optional: true, MarkdownDescription: routingModelsDescription + " Use the same entry format and limits as `default`. When `models` changes, Terraform replaces the map.",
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
						Required: true, MarkdownDescription: "Action for a routing field that has no rule in `fields`. Use `ignore` or `reject`.",
						Validators: []validator.String{stringvalidator.OneOf("ignore", "reject")},
					},
					"fields": schema.MapAttribute{
						Required: true, ElementType: types.StringType, MarkdownDescription: "Action for each named routing field. Use `allow`, `ignore`, or `reject`. Use an empty map to apply `default_action` to every field.",
						Validators: []validator.Map{
							// Keep these keys in sync with the API schema. The SDK can only
							// serialize keys declared in its generated request model.
							mapvalidator.KeysAre(stringvalidator.OneOf("provider.allow_fallbacks", "provider.ignore", "provider.only", "provider.order", "provider.sort")),
							mapvalidator.ValueStringsAre(stringvalidator.OneOf("allow", "ignore", "reject")),
						},
					},
				},
			},
			"id": schema.StringAttribute{
				Computed: true, Description: "Routing configuration ID.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"created_at": schema.StringAttribute{
				Computed: true, Description: "Time when the API created the configuration (RFC 3339).",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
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
