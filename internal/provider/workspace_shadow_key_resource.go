package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"

	"github.com/OpenRouterTeam/terraform-provider-openrouter/internal/explicitnull"
	"github.com/OpenRouterTeam/terraform-provider-openrouter/internal/sdk/models/operations"
	"github.com/OpenRouterTeam/terraform-provider-openrouter/internal/sdk/models/shared"
	"github.com/OpenRouterTeam/terraform-provider-openrouter/internal/sdk/retry"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type workspaceShadowKeyResource struct{ routingClient }

var _ resource.ResourceWithModifyPlan = (*workspaceShadowKeyResource)(nil)

type workspaceShadowKey struct {
	WorkspaceID types.String `tfsdk:"workspace_id"`
	KeyHash     types.String `tfsdk:"key_hash"`
}

var shadowKeyHashPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

func NewWorkspaceShadowKeyResource() resource.Resource { return &workspaceShadowKeyResource{} }

func (binding *workspaceShadowKeyResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_workspace_shadow_key"
}

func (binding *workspaceShadowKeyResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	binding.configure(req.ProviderData, &resp.Diagnostics)
}

func (binding *workspaceShadowKeyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Assigns the workspace-owned API key that runs and pays for shadow copies. Enterprise private beta. Requires an organization management key with `workspace:write`, `api_keys:read` and `shadow_rules:write`. Import an existing assignment by workspace UUID. Destroy clears the assignment, not the API key or workspace. Manage each assignment from one Terraform state. The ownership check and write are separate requests, so avoid concurrent changes through the dashboard or API.\n\nWhen rotating a Terraform-managed key, set `create_before_destroy` on the API key so Terraform switches the assignment before deleting the old key. Creating and deleting keys also requires `api_keys:write`.",
		Attributes: map[string]schema.Attribute{
			"workspace_id": schema.StringAttribute{Required: true, Description: "Workspace UUID. Changing it replaces the assignment. If the destination is known during planning, Terraform checks that it exists and has no shadow key before removing the current assignment.", Validators: []validator.String{routingWorkspaceUUIDValidator}, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}},
			"key_hash":     schema.StringAttribute{Required: true, MarkdownDescription: "The `hash` of a live API key owned by this workspace. Never pass the key secret.", Validators: []validator.String{stringvalidator.RegexMatches(shadowKeyHashPattern, "Expected a lowercase SHA-256 key hash.")}},
		},
	}
}

func (binding *workspaceShadowKeyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importShadowID(ctx, "workspace_id", req, resp)
}

func (binding *workspaceShadowKeyResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() || binding.client == nil {
		return
	}
	var prior, plan workspaceShadowKey
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || plan.WorkspaceID.IsUnknown() || plan.WorkspaceID.IsNull() || plan.WorkspaceID.Equal(prior.WorkspaceID) {
		return
	}
	binding.checkDestination(ctx, plan.WorkspaceID.ValueString(), &resp.Diagnostics)
}

func (binding *workspaceShadowKeyResource) checkDestination(ctx context.Context, workspace string, diags *diag.Diagnostics) {
	current, found := binding.lookup(ctx, workspace, diags)
	if diags.HasError() {
		return
	}
	if !found {
		diags.AddError("Destination workspace not found", "Check the workspace UUID and management key access before assigning a shadow key.")
	} else if !current.IsNull() {
		diags.AddError("Workspace already has a shadow key", "Import the assignment by workspace UUID before changing it.")
	}
}

func (binding *workspaceShadowKeyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan workspaceShadowKey
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	binding.checkDestination(ctx, plan.WorkspaceID.ValueString(), &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	binding.write(ctx, plan, &resp.State, &resp.Diagnostics)
}

func (binding *workspaceShadowKeyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var prior workspaceShadowKey
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}
	current, _ := binding.lookup(ctx, prior.WorkspaceID.ValueString(), &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if current.IsNull() {
		resp.State.RemoveResource(ctx)
		return
	}
	if !prior.KeyHash.IsNull() && !prior.KeyHash.Equal(current) {
		changedShadowKey(&resp.Diagnostics)
		return
	}
	prior.KeyHash = current
	resp.Diagnostics.Append(resp.State.Set(ctx, &prior)...)
}

func (binding *workspaceShadowKeyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var prior, plan workspaceShadowKey
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	current, _ := binding.lookup(ctx, prior.WorkspaceID.ValueString(), &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if !current.Equal(prior.KeyHash) {
		changedShadowKey(&resp.Diagnostics)
		return
	}
	binding.write(ctx, plan, &resp.State, &resp.Diagnostics)
}

func (binding *workspaceShadowKeyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var prior workspaceShadowKey
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}
	current, _ := binding.lookup(ctx, prior.WorkspaceID.ValueString(), &resp.Diagnostics)
	if resp.Diagnostics.HasError() || current.IsNull() {
		return
	}
	if !current.Equal(prior.KeyHash) {
		changedShadowKey(&resp.Diagnostics)
		return
	}
	prior.KeyHash = types.StringNull()
	binding.write(ctx, prior, &resp.State, &resp.Diagnostics)
}

func changedShadowKey(diags *diag.Diagnostics) {
	diags.AddError("Workspace shadow key changed outside Terraform", "Refusing to overwrite or clear another assignment. Check the workspace, then remove the stale binding from state and import its replacement if intended.")
}

func (binding *workspaceShadowKeyResource) lookup(ctx context.Context, workspace string, diags *diag.Diagnostics) (types.String, bool) {
	result, err := binding.client.Workspaces.Get(ctx, operations.GetWorkspaceRequest{ID: workspace})
	if err != nil {
		shadowCallError(ctx, err, diags)
		return types.StringUnknown(), false
	}
	if result.StatusCode == http.StatusNotFound {
		return types.StringNull(), false
	}
	if result.StatusCode != http.StatusOK || result.GetWorkspaceResponse == nil {
		shadowStatusError(ctx, result.RawResponse, diags)
		return types.StringUnknown(), false
	}
	return shadowKeyFromResponse(result.RawResponse, workspace, diags), true
}

func shadowKeyFromResponse(response *http.Response, workspace string, diags *diag.Diagnostics) types.String {
	var payload struct {
		Data struct {
			ID   string          `json:"id"`
			Hash json.RawMessage `json:"shadow_api_key_hash"`
		} `json:"data"`
	}
	if response == nil || response.Body == nil || json.NewDecoder(response.Body).Decode(&payload) != nil || payload.Data.ID != workspace {
		diags.AddError("Invalid shadow key response", "Expected the requested workspace in the management API response.")
		return types.StringUnknown()
	}
	if payload.Data.Hash == nil {
		diags.AddError("Workspace shadow key is not visible", "Check private beta access and the organization management key's workspace, API key and shadow rule permissions. An omitted field does not mean the assignment was cleared.")
		return types.StringUnknown()
	}
	var hash *string
	if json.Unmarshal(payload.Data.Hash, &hash) != nil || (hash != nil && !shadowKeyHashPattern.MatchString(*hash)) {
		diags.AddError("Invalid shadow key response", "Expected a key hash or null.")
		return types.StringUnknown()
	}
	return types.StringPointerValue(hash)
}

func (binding *workspaceShadowKeyResource) write(ctx context.Context, plan workspaceShadowKey, state *tfsdk.State, diags *diag.Diagnostics) {
	if plan.KeyHash.IsNull() {
		ctx = explicitnull.WithFields(ctx, "shadow_api_key_hash")
	}
	result, err := binding.client.Workspaces.Update(ctx, operations.UpdateWorkspaceRequest{
		ID: plan.WorkspaceID.ValueString(), Body: shared.UpdateWorkspaceRequest{ShadowAPIKeyHash: plan.KeyHash.ValueStringPointer()},
	}, operations.WithRetries(retry.Config{Strategy: "none"}))
	if err != nil {
		shadowCallError(ctx, err, diags)
		return
	}
	if result.StatusCode != http.StatusOK || result.UpdateWorkspaceResponse == nil {
		shadowStatusError(ctx, result.RawResponse, diags)
		return
	}
	actual := shadowKeyFromResponse(result.RawResponse, plan.WorkspaceID.ValueString(), diags)
	if diags.HasError() {
		return
	}
	if !actual.Equal(plan.KeyHash) {
		diags.AddError("Workspace shadow key was not applied", "The API did not confirm the requested assignment. Check shadow routing access before retrying.")
		return
	}
	if !actual.IsNull() {
		diags.Append(state.Set(ctx, &plan)...)
	}
}
