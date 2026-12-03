package provider

import (
	"context"
	"fmt"
	"net/http"

	"github.com/OpenRouterTeam/terraform-provider-openrouter/internal/explicitnull"
	"github.com/OpenRouterTeam/terraform-provider-openrouter/internal/sdk"
	"github.com/OpenRouterTeam/terraform-provider-openrouter/internal/sdk/models/operations"
	"github.com/OpenRouterTeam/terraform-provider-openrouter/internal/sdk/models/shared"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ resource.Resource = &GuardrailPolicyScimGroupAssignmentResource{}
var _ resource.ResourceWithImportState = &GuardrailPolicyScimGroupAssignmentResource{}

func NewGuardrailPolicyScimGroupAssignmentResource() resource.Resource {
	return &GuardrailPolicyScimGroupAssignmentResource{}
}

// GuardrailPolicyScimGroupAssignmentResource manages the guardrail policy
// assignments attached to a single SCIM group mapping.
type GuardrailPolicyScimGroupAssignmentResource struct {
	client *sdk.OpenRouter
}

type GuardrailPolicyScimGroupAssignmentResourceModel struct {
	ID                types.String `tfsdk:"id"`
	MappingID         types.String `tfsdk:"mapping_id"`
	Budget            types.String `tfsdk:"budget"`
	ModelAvailability types.String `tfsdk:"model_availability"`
	Moderation        types.String `tfsdk:"moderation"`
	RateLimit         types.String `tfsdk:"rate_limit"`
	ScimGroupID       types.String `tfsdk:"scim_group_id"`
	WorkspaceID       types.String `tfsdk:"workspace_id"`
}

func (r *GuardrailPolicyScimGroupAssignmentResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_guardrail_policy_scim_group_assignment"
}

func (r *GuardrailPolicyScimGroupAssignmentResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages the guardrail policies attached to a SCIM group mapping (`openrouter_scim_group_mapping`). Enterprise private beta feature.\n\n" +
			"Members of the mapped SCIM group receive each attached policy in that mapping's workspace unless they have a manual assignment or opted out. When a member belongs to several mapped groups, the least restrictive policy of each type applies.\n\n" +
			"This resource is authoritative for `budget`, `model_availability`, and `moderation` on the referenced `mapping_id`: omitting one of those attributes (or removing it from configuration) clears that policy type with an explicit `null`, and destroying the resource clears all managed policy types.\n\n" +
			"`rate_limit` is opt-in and only managed when configured (or when non-null at `terraform import` time): when omitted from configuration, `rate_limit` is neither sent on writes nor adopted into state on create/refresh, so any pre-existing or out-of-band capacity policy is preserved across create, refresh, update, and destroy, and organizations without capacity policies enabled do not hit `403`. Removing a Terraform-managed `rate_limit` (or destroying a resource that manages one) clears it with an explicit `null`.\n\n" +
			"Changing `mapping_id` replaces the resource.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed: true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
				Description: "Unique identifier of the assignment (same as `mapping_id`).",
			},
			"mapping_id": schema.StringAttribute{
				Required: true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators:  []validator.String{stringvalidator.LengthAtLeast(1)},
				Description: "ID of the SCIM group mapping (`openrouter_scim_group_mapping.example.id`). Requires replacement if changed.",
			},
			"budget": schema.StringAttribute{
				Optional:    true,
				Validators:  []validator.String{stringvalidator.LengthAtLeast(1)},
				Description: "ID of the budget guardrail policy (`openrouter_guardrail_policy_budget`) to attach to this SCIM group mapping. Omit or set to `null` to clear.",
			},
			"model_availability": schema.StringAttribute{
				Optional:    true,
				Validators:  []validator.String{stringvalidator.LengthAtLeast(1)},
				Description: "ID of the model availability guardrail policy (`openrouter_guardrail_policy_model_availability`) to attach to this SCIM group mapping. Omit or set to `null` to clear.",
			},
			"moderation": schema.StringAttribute{
				Optional:    true,
				Validators:  []validator.String{stringvalidator.LengthAtLeast(1)},
				Description: "ID of the moderation guardrail policy (`openrouter_guardrail_policy_moderation`) to attach to this SCIM group mapping. Omit or set to `null` to clear.",
			},
			"rate_limit": schema.StringAttribute{
				Optional:    true,
				Validators:  []validator.String{stringvalidator.LengthAtLeast(1)},
				Description: "ID of the capacity (`rate_limit`) guardrail policy to attach to this SCIM group mapping. Enterprise private beta feature that also requires capacity policies to be enabled for the organization (a custom plan); the API answers `403` otherwise. Only sent when configured or when clearing a previously set value.",
			},
			"scim_group_id": schema.StringAttribute{
				Computed: true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
				Description: "SCIM group ID associated with the mapping.",
			},
			"workspace_id": schema.StringAttribute{
				Computed: true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
				Description: "Workspace ID associated with the mapping.",
			},
		},
	}
}

func (r *GuardrailPolicyScimGroupAssignmentResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}

	client, ok := req.ProviderData.(*sdk.OpenRouter)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Resource Configure Type",
			fmt.Sprintf("Expected *sdk.OpenRouter, got: %T. Please report this issue to the provider developers.", req.ProviderData),
		)
		return
	}

	r.client = client
}

func (r *GuardrailPolicyScimGroupAssignmentResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data GuardrailPolicyScimGroupAssignmentResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	includeRateLimit := !data.RateLimit.IsNull() && !data.RateLimit.IsUnknown()
	updated, diags := r.patch(ctx, data, includeRateLimit)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	populateScimGroupPolicyAssignmentModel(&data, updated, includeRateLimit)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *GuardrailPolicyScimGroupAssignmentResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data GuardrailPolicyScimGroupAssignmentResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	importedBytes, privateDiags := req.Private.GetKey(ctx, "imported")
	resp.Diagnostics.Append(privateDiags...)
	if resp.Diagnostics.HasError() {
		return
	}
	isImport := len(importedBytes) > 0
	if isImport {
		resp.Diagnostics.Append(resp.Private.SetKey(ctx, "imported", nil)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	mappingID := data.MappingID.ValueString()
	res, err := r.client.GuardrailPolicies.GetScimGroupPolicyAssignment(ctx, operations.GetScimGroupPolicyAssignmentRequest{
		MappingID: mappingID,
	})
	if err != nil {
		resp.Diagnostics.AddError("failure to invoke API", err.Error())
		return
	}
	if res == nil {
		resp.Diagnostics.AddError("unexpected response from API", "nil response")
		return
	}
	if res.StatusCode == 404 {
		resp.Diagnostics.Append(r.confirmScimGroupMappingGone(ctx, mappingID,
			scimGroupPolicyAssignmentErrorMessage(res.RawResponse, res.BadRequestResponse, res.ForbiddenResponse, res.NotFoundResponse, res.ConflictResponse, res.UnauthorizedResponse, res.InternalServerResponse))...)
		if resp.Diagnostics.HasError() {
			return
		}
		resp.State.RemoveResource(ctx)
		return
	}
	if res.StatusCode != 200 || res.ScimGroupPolicyAssignmentResponse == nil {
		resp.Diagnostics.AddError(
			fmt.Sprintf("failed to read SCIM group policy assignment for mapping %q", mappingID),
			fmt.Sprintf("API returned status %d: %s", res.StatusCode, scimGroupPolicyAssignmentErrorMessage(res.RawResponse, res.BadRequestResponse, res.ForbiddenResponse, res.NotFoundResponse, res.ConflictResponse, res.UnauthorizedResponse, res.InternalServerResponse)),
		)
		return
	}

	// Only refresh rate_limit into state if Terraform already manages it or on
	// initial import; otherwise leave it null so out-of-band capacity policies
	// are neither adopted nor cleared on subsequent updates/destroys.
	manageRateLimit := isImport || (!data.RateLimit.IsNull() && !data.RateLimit.IsUnknown())
	populateScimGroupPolicyAssignmentModel(&data, &res.ScimGroupPolicyAssignmentResponse.Data, manageRateLimit)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *GuardrailPolicyScimGroupAssignmentResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan GuardrailPolicyScimGroupAssignmentResourceModel
	var state GuardrailPolicyScimGroupAssignmentResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	planHasRateLimit := !plan.RateLimit.IsNull() && !plan.RateLimit.IsUnknown()
	stateHasRateLimit := !state.RateLimit.IsNull() && !state.RateLimit.IsUnknown()
	// Send rate_limit only if configured in plan OR previously managed in state (to clear it).
	includeRateLimit := planHasRateLimit || stateHasRateLimit

	updated, diags := r.patch(ctx, plan, includeRateLimit)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	populateScimGroupPolicyAssignmentModel(&plan, updated, planHasRateLimit)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *GuardrailPolicyScimGroupAssignmentResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state GuardrailPolicyScimGroupAssignmentResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	cleared := GuardrailPolicyScimGroupAssignmentResourceModel{
		MappingID: state.MappingID,
	}
	includeRateLimit := !state.RateLimit.IsNull() && !state.RateLimit.IsUnknown()

	_, diags := r.patchAllowNotFound(ctx, cleared, includeRateLimit)
	resp.Diagnostics.Append(diags...)
}

func (r *GuardrailPolicyScimGroupAssignmentResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.Private.SetKey(ctx, "imported", []byte("true"))...)
	resource.ImportStatePassthroughID(ctx, path.Root("mapping_id"), req, resp)
}

func (r *GuardrailPolicyScimGroupAssignmentResource) patch(
	ctx context.Context,
	data GuardrailPolicyScimGroupAssignmentResourceModel,
	includeRateLimit bool,
) (*shared.ScimGroupPolicyAssignment, diag.Diagnostics) {
	return r.doPatch(ctx, data, includeRateLimit, false)
}

func (r *GuardrailPolicyScimGroupAssignmentResource) patchAllowNotFound(
	ctx context.Context,
	data GuardrailPolicyScimGroupAssignmentResourceModel,
	includeRateLimit bool,
) (*shared.ScimGroupPolicyAssignment, diag.Diagnostics) {
	return r.doPatch(ctx, data, includeRateLimit, true)
}

func (r *GuardrailPolicyScimGroupAssignmentResource) doPatch(
	ctx context.Context,
	data GuardrailPolicyScimGroupAssignmentResourceModel,
	includeRateLimit bool,
	allowNotFound bool,
) (*shared.ScimGroupPolicyAssignment, diag.Diagnostics) {
	var diags diag.Diagnostics
	var body shared.UpdateScimGroupPolicyAssignmentRequest
	var nulls []string

	if !data.Budget.IsNull() && !data.Budget.IsUnknown() {
		v := data.Budget.ValueString()
		body.Budget = &v
	} else {
		nulls = append(nulls, "budget")
	}

	if !data.ModelAvailability.IsNull() && !data.ModelAvailability.IsUnknown() {
		v := data.ModelAvailability.ValueString()
		body.ModelAvailability = &v
	} else {
		nulls = append(nulls, "model_availability")
	}

	if !data.Moderation.IsNull() && !data.Moderation.IsUnknown() {
		v := data.Moderation.ValueString()
		body.Moderation = &v
	} else {
		nulls = append(nulls, "moderation")
	}

	if includeRateLimit {
		if !data.RateLimit.IsNull() && !data.RateLimit.IsUnknown() {
			v := data.RateLimit.ValueString()
			body.RateLimit = &v
		} else {
			nulls = append(nulls, "rate_limit")
		}
	}

	patchCtx := ctx
	if len(nulls) > 0 {
		patchCtx = explicitnull.WithFields(ctx, nulls...)
	}

	mappingID := data.MappingID.ValueString()
	res, err := r.client.GuardrailPolicies.UpdateScimGroupPolicyAssignment(patchCtx, operations.UpdateScimGroupPolicyAssignmentRequest{
		MappingID: mappingID,
		Body:      body,
	})
	if err != nil {
		diags.AddError("failure to invoke API", err.Error())
		return nil, diags
	}
	if res == nil {
		diags.AddError("unexpected response from API", "nil response")
		return nil, diags
	}
	if allowNotFound && res.StatusCode == 404 {
		diags.Append(r.confirmScimGroupMappingGone(ctx, mappingID,
			scimGroupPolicyAssignmentErrorMessage(res.RawResponse, res.BadRequestResponse, res.ForbiddenResponse, res.NotFoundResponse, res.ConflictResponse, res.UnauthorizedResponse, res.InternalServerResponse))...)
		return nil, diags
	}
	if res.StatusCode != 200 || res.ScimGroupPolicyAssignmentResponse == nil {
		diags.AddError(
			fmt.Sprintf("failed to update SCIM group policy assignment for mapping %q", mappingID),
			fmt.Sprintf("API returned status %d: %s", res.StatusCode, scimGroupPolicyAssignmentErrorMessage(res.RawResponse, res.BadRequestResponse, res.ForbiddenResponse, res.NotFoundResponse, res.ConflictResponse, res.UnauthorizedResponse, res.InternalServerResponse)),
		)
		return nil, diags
	}

	return &res.ScimGroupPolicyAssignmentResponse.Data, diags
}

// confirmScimGroupMappingGone decides what a 404 from the assignment route
// means, and returns no diagnostics only when the mapping, and with it the
// assignment, is gone.
//
// The status alone cannot say. The /guardrails/policies/assignments/* routes
// answer 404 for an organization without the guardrails backend while its
// assignments are still in place (see guardrailPolicyAssignmentPolicyAbsent),
// and the spec documents only the generic "Resource not found" for this route,
// so there is no measured message that separates a deleted mapping from an
// unavailable route. Read as absence, that 404 would drop the resource from
// state on refresh, and the next plan would re-create it; or let a destroy
// report success while its policies stayed attached.
//
// The SCIM group-mapping route is not served by the guardrails backend, so its
// answer settles it: a 404 there means the mapping is gone, a 200 means the
// assignment route was unavailable, and anything else is an error. It needs
// `scim:view`, which the assignment route already requires.
func (r *GuardrailPolicyScimGroupAssignmentResource) confirmScimGroupMappingGone(ctx context.Context, mappingID string, assignmentMessage string) diag.Diagnostics {
	var diags diag.Diagnostics

	res, err := r.client.Scim.Read(ctx, operations.GetScimGroupMappingRequest{ID: mappingID})
	if err != nil {
		diags.AddError("failure to invoke API", redactSensitiveValues(ctx, err.Error()))
		return diags
	}
	if res == nil {
		diags.AddError("unexpected response from API", "nil response")
		return diags
	}

	switch res.StatusCode {
	case http.StatusNotFound:
		return diags
	case http.StatusOK:
		diags.AddError(
			fmt.Sprintf("SCIM group policy assignment route answered 404, but SCIM group mapping %q still exists", mappingID),
			fmt.Sprintf("The guardrail policy assignment route returned 404 (%s) while the SCIM group mapping route still returns the mapping, so the assignment was not treated as removed. "+
				"This usually means guardrails are unavailable for this organization. Re-run once the route answers again.", assignmentMessage),
		)
	default:
		diags.AddError(
			fmt.Sprintf("failed to confirm whether SCIM group mapping %q still exists", mappingID),
			fmt.Sprintf("The guardrail policy assignment route returned 404 (%s), and reading the SCIM group mapping returned status %d: %s",
				assignmentMessage, res.StatusCode, apiErrorMessageWithForbidden(res.RawResponse, nil, res.ForbiddenResponse, res.NotFoundResponse, res.UnauthorizedResponse, res.InternalServerResponse)),
		)
	}
	return diags
}

func populateScimGroupPolicyAssignmentModel(data *GuardrailPolicyScimGroupAssignmentResourceModel, a *shared.ScimGroupPolicyAssignment, manageRateLimit bool) {
	data.ID = types.StringValue(a.ScimGroupMappingID)
	data.MappingID = types.StringValue(a.ScimGroupMappingID)
	data.ScimGroupID = types.StringValue(a.ScimGroupID)
	data.WorkspaceID = types.StringValue(a.WorkspaceID)
	data.Budget = types.StringPointerValue(a.Budget)
	data.ModelAvailability = types.StringPointerValue(a.ModelAvailability)
	data.Moderation = types.StringPointerValue(a.Moderation)
	if manageRateLimit {
		data.RateLimit = types.StringPointerValue(a.RateLimit)
	} else {
		data.RateLimit = types.StringNull()
	}
}

func scimGroupPolicyAssignmentErrorMessage(
	raw *http.Response,
	badReq *shared.BadRequestResponse,
	forbidden *shared.ForbiddenResponse,
	notFound *shared.NotFoundResponse,
	conflict *shared.ConflictResponse,
	unauthorized *shared.UnauthorizedResponse,
	internal *shared.InternalServerResponse,
) string {
	if conflict != nil && conflict.Error.Message != "" {
		return conflict.Error.Message
	}
	return apiErrorMessageWithForbidden(raw, badReq, forbidden, notFound, unauthorized, internal)
}
