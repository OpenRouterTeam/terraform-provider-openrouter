package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"

	"github.com/OpenRouterTeam/terraform-provider-openrouter/internal/explicitnull"
	"github.com/OpenRouterTeam/terraform-provider-openrouter/internal/sdk/models/operations"
	"github.com/OpenRouterTeam/terraform-provider-openrouter/internal/sdk/models/shared"
	"github.com/OpenRouterTeam/terraform-provider-openrouter/internal/sdk/retry"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type shadowRuleResource struct{ routingClient }

type shadowRuleModel struct {
	ID            types.String `tfsdk:"id"`
	WorkspaceID   types.String `tfsdk:"workspace_id"`
	SourceModel   types.String `tfsdk:"source_model"`
	TargetModel   types.String `tfsdk:"target_model"`
	Endpoint      types.String `tfsdk:"target_endpoint_id"`
	ByokKey       types.String `tfsdk:"target_byok_key_id"`
	SamplePercent types.Int64  `tfsdk:"sample_percent"`
	Enabled       types.Bool   `tfsdk:"enabled"`
	CreatedAt     types.String `tfsdk:"created_at"`
	UpdatedAt     types.String `tfsdk:"updated_at"`
}

var shadowIDPattern = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)
var shadowIDValidator = stringvalidator.RegexMatches(shadowIDPattern, "Use a canonical lowercase UUID.")

func NewShadowRuleResource() resource.Resource { return &shadowRuleResource{} }

func (rule *shadowRuleResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_shadow_rule"
}

func (rule *shadowRuleResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	rule.configure(req.ProviderData, &resp.Diagnostics)
}

func (rule *shadowRuleResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	stable := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	modelValidators := []validator.String{stringvalidator.LengthBetween(1, 256)}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Copies matching requests to one pinned endpoint or BYOK key. Requires Enterprise private beta access.\n\n" +
			"**Before you start.** Set `OPENROUTER_MANAGEMENT_KEY` to a custom organization management key with `shadow_rules:write`, `private_endpoints:read`, `byok:read`, `workspace:write` and `api_keys:write` for the full example. Write includes read. The standard Read & Write preset cannot change shadow rules.\n\n" +
			"**Use two separate keys.** The management key authenticates Terraform. The example creates a workspace API key to run and pay for copies, then assigns its hash before creating the rule. Protect Terraform state because it contains the new API key secret. Even a paused rule requires an assigned key. Without one, the API returns HTTP 400 on create, edit or resume.\n\n" +
			"**Run the example.** Save the configuration as `main.tf` in an empty directory. Run `terraform init` and `terraform apply`. Enter the exact model variant permaslug and an eligible endpoint UUID for that model. To find endpoints for a workspace, query `openrouter_shadow_rule_targets` with `model` set to the permaslug.\n\n" +
			"**Start paused.** Review the target before changing `enabled` to `true` and applying again to copy 10% of matching requests. Omitting both `enabled` and `sample_percent` enables copying all matching requests.\n\n" +
			"**Using an existing workspace?** Omit `openrouter_workspace` and set the API key's `workspace_id` to the workspace UUID. If a shadow key is already assigned, keep only the rule and set its `workspace_id` directly. Managing only rules requires `shadow_rules:write`, `private_endpoints:read` and `byok:read`.\n\n" +
			"If creation times out or returns a server error, check `openrouter_shadow_rules` before applying again. Import any rule that was created by its UUID.",
		Attributes: map[string]schema.Attribute{
			"id":                 schema.StringAttribute{Computed: true, Description: "Rule UUID.", PlanModifiers: stable},
			"workspace_id":       schema.StringAttribute{Required: true, Description: "Workspace UUID. Changing it replaces the rule.", Validators: []validator.String{routingWorkspaceUUIDValidator}, PlanModifiers: replace},
			"source_model":       schema.StringAttribute{Required: true, Description: "Exact model variant permaslug to match. Changing it replaces the rule.", Validators: modelValidators, PlanModifiers: replace},
			"target_model":       schema.StringAttribute{Optional: true, Description: "Model variant permaslug to run. Omit to use the source model.", Validators: modelValidators},
			"target_endpoint_id": schema.StringAttribute{Optional: true, MarkdownDescription: "Endpoint UUID. Set exactly one of `target_endpoint_id` and `target_byok_key_id`.", Validators: []validator.String{shadowIDValidator, stringvalidator.ExactlyOneOf(path.MatchRoot("target_byok_key_id"))}},
			"target_byok_key_id": schema.StringAttribute{Optional: true, Description: "Public UUID of a BYOK credential, not the secret.", Validators: []validator.String{shadowIDValidator}},
			"sample_percent":     schema.Int64Attribute{Optional: true, Description: "Percentage of matching traffic to copy (1–100). Omit to copy all matching traffic.", Validators: []validator.Int64{int64validator.Between(1, 100)}},
			"enabled":            schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(true), Description: "Whether to copy traffic. Defaults to true."},
			"created_at":         schema.StringAttribute{Computed: true, Description: "Creation timestamp.", PlanModifiers: stable},
			"updated_at":         schema.StringAttribute{Computed: true, Description: "Last update timestamp."},
		},
	}
}

func importShadowID(ctx context.Context, attribute string, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if !shadowIDPattern.MatchString(req.ID) {
		resp.Diagnostics.AddError("Invalid import identifier", "Use a canonical lowercase UUID.")
		return
	}
	resource.ImportStatePassthroughID(ctx, path.Root(attribute), req, resp)
}

func (rule *shadowRuleResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importShadowID(ctx, "id", req, resp)
}

func (rule *shadowRuleResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan shadowRuleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	result, err := rule.client.ShadowRouting.Create(ctx, shared.CreateShadowRuleRequest{
		WorkspaceID: plan.WorkspaceID.ValueString(), SourceModel: plan.SourceModel.ValueString(),
		TargetModel: plan.TargetModel.ValueStringPointer(), TargetEndpointID: plan.Endpoint.ValueStringPointer(), TargetByokKeyID: plan.ByokKey.ValueStringPointer(),
		SamplePercent: plan.SamplePercent.ValueInt64Pointer(), Enabled: plan.Enabled.ValueBoolPointer(),
	}, operations.WithRetries(retry.Config{Strategy: "none"}))
	if err != nil {
		shadowCallError(ctx, err, &resp.Diagnostics)
		return
	}
	if result.StatusCode != http.StatusCreated || result.ShadowRuleResponse == nil {
		shadowStatusError(ctx, result.RawResponse, &resp.Diagnostics)
		return
	}
	setShadowState(ctx, &resp.State, result.ShadowRuleResponse.Data, &resp.Diagnostics)
}

func (rule *shadowRuleResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var id types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("id"), &id)...)
	if resp.Diagnostics.HasError() {
		return
	}
	rule.readShadowRule(ctx, id.ValueString(), true, &resp.State, &resp.Diagnostics)
}

func (client *routingClient) readShadowRule(ctx context.Context, id string, managed bool, state *tfsdk.State, diags *diag.Diagnostics) {
	result, err := client.client.ShadowRouting.Get(ctx, operations.GetShadowRuleRequest{ID: id})
	if err != nil {
		shadowCallError(ctx, err, diags)
		return
	}
	if managed && result.StatusCode == http.StatusNotFound && result.NotFoundResponse != nil {
		state.RemoveResource(ctx)
		return
	}
	if result.StatusCode != http.StatusOK || result.ShadowRuleResponse == nil {
		shadowStatusError(ctx, result.RawResponse, diags)
		return
	}
	setShadowState(ctx, state, result.ShadowRuleResponse.Data, diags)
}

func (rule *shadowRuleResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, prior shadowRuleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := shared.UpdateShadowRuleRequest{}
	var clear []string
	if !plan.Enabled.Equal(prior.Enabled) {
		body.Enabled = plan.Enabled.ValueBoolPointer()
	}
	if !plan.SamplePercent.Equal(prior.SamplePercent) {
		body.SamplePercent = plan.SamplePercent.ValueInt64Pointer()
		if plan.SamplePercent.IsNull() {
			clear = append(clear, "sample_percent")
		}
	}
	for _, field := range []struct {
		name           string
		next, previous types.String
		dest           **string
	}{
		{"target_model", plan.TargetModel, prior.TargetModel, &body.TargetModel},
		{"target_endpoint_id", plan.Endpoint, prior.Endpoint, &body.TargetEndpointID},
		{"target_byok_key_id", plan.ByokKey, prior.ByokKey, &body.TargetByokKeyID},
	} {
		if field.next.Equal(field.previous) {
			continue
		}
		if field.next.IsNull() {
			clear = append(clear, field.name)
		} else {
			*field.dest = field.next.ValueStringPointer()
		}
	}
	result, err := rule.client.ShadowRouting.Update(explicitnull.WithFields(ctx, clear...), operations.UpdateShadowRuleRequest{ID: prior.ID.ValueString(), Body: body})
	if err != nil {
		shadowCallError(ctx, err, &resp.Diagnostics)
		return
	}
	if result.StatusCode != http.StatusOK || result.ShadowRuleResponse == nil {
		shadowStatusError(ctx, result.RawResponse, &resp.Diagnostics)
		return
	}
	setShadowState(ctx, &resp.State, result.ShadowRuleResponse.Data, &resp.Diagnostics)
}

func (rule *shadowRuleResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var id types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("id"), &id)...)
	if resp.Diagnostics.HasError() {
		return
	}
	result, err := rule.client.ShadowRouting.Delete(ctx, operations.DeleteShadowRuleRequest{ID: id.ValueString()})
	if err != nil {
		shadowCallError(ctx, err, &resp.Diagnostics)
		return
	}
	if result.StatusCode == http.StatusNotFound && result.NotFoundResponse != nil {
		return
	}
	if result.StatusCode != http.StatusOK || result.DeleteShadowRuleResponse == nil {
		shadowStatusError(ctx, result.RawResponse, &resp.Diagnostics)
	}
}

func setShadowState(ctx context.Context, state *tfsdk.State, data any, diags *diag.Diagnostics) {
	value := routingValueFromAPI(ctx, state.Schema.Type(), data, diags)
	if !diags.HasError() {
		diags.Append(state.Set(ctx, value)...)
	}
}

func shadowCallError(ctx context.Context, err error, diags *diag.Diagnostics) {
	diags.AddError("Shadow routing request failed", redactSensitiveValues(ctx, err.Error()))
}

func shadowStatusError(ctx context.Context, response *http.Response, diags *diag.Diagnostics) {
	if response == nil {
		diags.AddError("Invalid shadow routing response", "No HTTP response received.")
		return
	}
	var payload struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	detail := "Unexpected API response."
	if response.Body != nil && json.NewDecoder(response.Body).Decode(&payload) == nil && payload.Error.Message != "" {
		detail = redactSensitiveValues(ctx, payload.Error.Message)
	}
	diags.AddError("Shadow routing request failed", fmt.Sprintf("HTTP %d %s: %s", response.StatusCode, http.StatusText(response.StatusCode), detail))
}
