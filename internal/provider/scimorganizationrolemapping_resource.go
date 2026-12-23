package provider

import (
	"context"
	"fmt"
	"net/http"

	"github.com/OpenRouterTeam/terraform-provider-openrouter/internal/sdk"
	"github.com/OpenRouterTeam/terraform-provider-openrouter/internal/sdk/models/operations"
	"github.com/OpenRouterTeam/terraform-provider-openrouter/internal/sdk/models/shared"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ resource.Resource = &ScimOrganizationRoleMappingResource{}
var _ resource.ResourceWithImportState = &ScimOrganizationRoleMappingResource{}

func NewScimOrganizationRoleMappingResource() resource.Resource {
	return &ScimOrganizationRoleMappingResource{}
}

// ScimOrganizationRoleMappingResource manages a SCIM group-to-organization-role
// mapping.
type ScimOrganizationRoleMappingResource struct {
	client *sdk.OpenRouter
}

type ScimOrganizationRoleMappingResourceModel struct {
	ID                   types.String `tfsdk:"id"`
	ScimGroupID          types.String `tfsdk:"scim_group_id"`
	ScimGroupDisplayName types.String `tfsdk:"scim_group_display_name"`
	Role                 types.String `tfsdk:"role"`
	Precedence           types.Int64  `tfsdk:"precedence"`
	CreatedAt            types.String `tfsdk:"created_at"`
	UpdatedAt            types.String `tfsdk:"updated_at"`
}

func (r *ScimOrganizationRoleMappingResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_scim_organization_role_mapping"
}

func (r *ScimOrganizationRoleMappingResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	identity := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	computedString := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	computedInt64 := []planmodifier.Int64{int64planmodifier.UseStateForUnknown()}

	resp.Schema = schema.Schema{
		MarkdownDescription: "Maps a SCIM group to an organization role (`admin`, `member` or `viewer`).\n\n" +
			"Members of the group receive that organization role on their next SCIM sync. " +
			"`viewer` grants read-only organization access and is available only to organizations with viewer roles enabled; other organizations receive a `400` error. " +
			"Organization role mapping must be enabled for the SCIM directory in the dashboard before creating or deleting mappings; otherwise writes return `409`.\n\n" +
			"Changing `scim_group_id` or `role` replaces the resource. Destroying the last `admin` mapping returns `409`; when rotating the sole `admin` mapping to a different SCIM group, create the new `admin` mapping before removing the old one (or set `lifecycle { create_before_destroy = true }`).",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:      true,
				PlanModifiers: computedString,
				Description:   "Unique identifier of the SCIM organization role mapping.",
			},
			"scim_group_id": schema.StringAttribute{
				Required:      true,
				PlanModifiers: identity,
				Validators:    []validator.String{stringvalidator.LengthAtLeast(1)},
				Description:   "ID of the SCIM group (from `data.openrouter_scim_groups`). Requires replacement if changed.",
			},
			"scim_group_display_name": schema.StringAttribute{
				Computed:    true,
				Description: "Display name of the mapped SCIM group.",
			},
			"role": schema.StringAttribute{
				Required:      true,
				PlanModifiers: identity,
				Validators: []validator.String{stringvalidator.OneOf(
					string(shared.CreateScimOrganizationRoleMappingRequestRoleAdmin),
					string(shared.CreateScimOrganizationRoleMappingRequestRoleMember),
					string(shared.CreateScimOrganizationRoleMappingRequestRoleViewer),
				)},
				Description: "Organization role granted to members of the mapped SCIM group. Must be one of `admin`, `member` or `viewer`. `viewer` grants read-only organization access and is available only to organizations with viewer roles enabled; other organizations receive a 400 error. Requires replacement if changed.",
			},
			"precedence": schema.Int64Attribute{
				Computed:      true,
				PlanModifiers: computedInt64,
				Description:   "Resolution order when a user belongs to several mapped groups; lower values take precedence.",
			},
			"created_at": schema.StringAttribute{
				Computed:      true,
				PlanModifiers: computedString,
				Description:   "ISO 8601 timestamp of when the mapping was created.",
			},
			"updated_at": schema.StringAttribute{
				Computed:    true,
				Description: "ISO 8601 timestamp of when the mapping was last updated.",
			},
		},
	}
}

func (r *ScimOrganizationRoleMappingResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *ScimOrganizationRoleMappingResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data ScimOrganizationRoleMappingResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	res, err := r.client.Scim.CreateOrganizationRoleMapping(ctx, shared.CreateScimOrganizationRoleMappingRequest{
		ScimGroupID: data.ScimGroupID.ValueString(),
		Role:        shared.CreateScimOrganizationRoleMappingRequestRole(data.Role.ValueString()),
	})
	if err != nil {
		resp.Diagnostics.AddError("failure to invoke API", redactSensitiveValues(ctx, err.Error()))
		return
	}
	if res == nil {
		resp.Diagnostics.AddError("unexpected response from API", "nil response")
		return
	}
	if res.StatusCode != http.StatusCreated || res.CreateScimOrganizationRoleMappingResponse == nil {
		resp.Diagnostics.AddError(
			"failed to create SCIM organization role mapping",
			fmt.Sprintf("API returned status %d: %s", res.StatusCode, apiErrorMessageWithConflict(res.RawResponse, res.BadRequestResponse, res.ConflictResponse, res.ForbiddenResponse, res.NotFoundResponse, res.UnauthorizedResponse, res.InternalServerResponse)),
		)
		return
	}

	setScimOrgRoleMappingState(&data, &res.CreateScimOrganizationRoleMappingResponse.Data)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *ScimOrganizationRoleMappingResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data ScimOrganizationRoleMappingResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	mapping, diags := r.findMapping(ctx, data.ID.ValueString())
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if mapping == nil {
		resp.State.RemoveResource(ctx)
		return
	}

	setScimOrgRoleMappingState(&data, mapping)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

// Update is only reachable without attribute changes because every
// configurable attribute requires replacement.
func (r *ScimOrganizationRoleMappingResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var data ScimOrganizationRoleMappingResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *ScimOrganizationRoleMappingResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data ScimOrganizationRoleMappingResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := data.ID.ValueString()
	res, err := r.client.Scim.DeleteOrganizationRoleMapping(ctx, operations.DeleteScimOrganizationRoleMappingRequest{
		ID: id,
	})
	if err != nil {
		resp.Diagnostics.AddError("failure to invoke API", redactSensitiveValues(ctx, err.Error()))
		return
	}
	if res == nil {
		resp.Diagnostics.AddError("unexpected response from API", "nil response")
		return
	}
	if res.StatusCode == http.StatusNotFound {
		return
	}
	if res.StatusCode != http.StatusOK || res.DeleteScimOrganizationRoleMappingResponse == nil {
		resp.Diagnostics.AddError(
			fmt.Sprintf("failed to delete SCIM organization role mapping %q", id),
			fmt.Sprintf("API returned status %d: %s", res.StatusCode, apiErrorMessageWithConflict(res.RawResponse, res.BadRequestResponse, res.ConflictResponse, res.ForbiddenResponse, res.NotFoundResponse, res.UnauthorizedResponse, res.InternalServerResponse)),
		)
		return
	}
}

func (r *ScimOrganizationRoleMappingResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func (r *ScimOrganizationRoleMappingResource) findMapping(ctx context.Context, id string) (*shared.ScimOrganizationRoleMapping, diag.Diagnostics) {
	var diags diag.Diagnostics

	res, err := r.client.Scim.ListOrganizationRoleMappings(ctx)
	if err != nil {
		diags.AddError("failure to invoke API", redactSensitiveValues(ctx, err.Error()))
		return nil, diags
	}
	if res == nil {
		diags.AddError("unexpected response from API", "nil response")
		return nil, diags
	}
	// A non-200 is an error, never an absence. A mapping that was deleted is
	// missing from a 200 list, which the loop below handles; a 404 here means
	// the whole route is unavailable, which says nothing about this mapping.
	// Dropping the resource from state on it would plan a POST of a mapping that
	// likely still exists.
	if res.StatusCode != http.StatusOK || res.ListScimOrganizationRoleMappingsResponse == nil {
		diags.AddError(
			"failed to list SCIM organization role mappings",
			fmt.Sprintf("API returned status %d: %s", res.StatusCode, apiErrorMessageWithConflict(res.RawResponse, nil, nil, res.ForbiddenResponse, res.NotFoundResponse, res.UnauthorizedResponse, res.InternalServerResponse)),
		)
		return nil, diags
	}

	for i := range res.ListScimOrganizationRoleMappingsResponse.Data {
		if res.ListScimOrganizationRoleMappingsResponse.Data[i].ID == id {
			return &res.ListScimOrganizationRoleMappingsResponse.Data[i], diags
		}
	}
	return nil, diags
}

func setScimOrgRoleMappingState(data *ScimOrganizationRoleMappingResourceModel, mapping *shared.ScimOrganizationRoleMapping) {
	data.ID = types.StringValue(mapping.ID)
	if mapping.ScimGroupID != nil {
		data.ScimGroupID = types.StringValue(*mapping.ScimGroupID)
	} else {
		data.ScimGroupID = types.StringNull()
	}
	data.ScimGroupDisplayName = types.StringValue(mapping.ScimGroupDisplayName)
	data.Role = types.StringValue(string(mapping.Role))
	data.Precedence = types.Int64Value(mapping.Precedence)
	data.CreatedAt = types.StringValue(mapping.CreatedAt)
	data.UpdatedAt = types.StringValue(mapping.UpdatedAt)
}
