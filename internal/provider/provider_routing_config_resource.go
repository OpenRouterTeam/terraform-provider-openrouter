package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/OpenRouterTeam/terraform-provider-openrouter/internal/explicitnull"
	"github.com/OpenRouterTeam/terraform-provider-openrouter/internal/sdk"
	"github.com/OpenRouterTeam/terraform-provider-openrouter/internal/sdk/models/operations"
	"github.com/OpenRouterTeam/terraform-provider-openrouter/internal/sdk/models/shared"
	"github.com/OpenRouterTeam/terraform-provider-openrouter/internal/sdk/retry"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

const routingConfigName = "_workspace_routing_config"

var routingOverrideFields = []string{"provider.allow_fallbacks", "provider.ignore", "provider.only", "provider.order", "provider.sort"}

type providerRoutingConfigResource struct{ routingClient }

var (
	_ resource.ResourceWithConfigure   = (*providerRoutingConfigResource)(nil)
	_ resource.ResourceWithImportState = (*providerRoutingConfigResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*providerRoutingConfigResource)(nil)
)

func NewProviderRoutingConfigResource() resource.Resource { return &providerRoutingConfigResource{} }

func (r *providerRoutingConfigResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + routingConfigName
}

func (r *providerRoutingConfigResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = routingResourceSchema()
}

func (r *providerRoutingConfigResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.configure(req.ProviderData, &resp.Diagnostics)
}

// Validate the effective plan, after Terraform applies ignore_changes. Validating
// raw configuration would reject an externally managed section that remains in state.
func (r *providerRoutingConfigResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	if !req.State.Raw.IsNull() && r.client != nil {
		var oldWorkspace, newWorkspace types.String
		resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("workspace_id"), &oldWorkspace)...)
		resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("workspace_id"), &newWorkspace)...)
		if resp.Diagnostics.HasError() {
			return
		}
		if !newWorkspace.IsUnknown() && !newWorkspace.IsNull() && !newWorkspace.Equal(oldWorkspace) {
			if existing := r.get(ctx, newWorkspace.ValueString(), &resp.Diagnostics); existing != nil {
				resp.Diagnostics.AddError(
					"Provider routing configuration already exists",
					fmt.Sprintf("Import the existing configuration using workspace_id %q before managing it, or remove it before replacing this resource.", newWorkspace.ValueString()),
				)
			}
			if resp.Diagnostics.HasError() {
				return
			}
		}
	}
	plan := map[string]tftypes.Value{}
	if err := req.Plan.Raw.As(&plan); err != nil {
		resp.Diagnostics.AddError("Invalid routing plan", err.Error())
		return
	}
	for _, name := range []string{"default", "models", "request_overrides"} {
		if !plan[name].IsNull() {
			return
		}
	}
	resp.Diagnostics.AddError("Missing routing configuration", "At least one of default, models, or request_overrides must be set.")
}

func (r *providerRoutingConfigResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan types.Object
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	workspace := plan.Attributes()["workspace_id"].(types.String).ValueString()
	// PATCH is an upsert. Require import rather than overwriting an existing configuration.
	if existing := r.get(ctx, workspace, &resp.Diagnostics); existing != nil {
		resp.Diagnostics.AddError("Provider routing configuration already exists", fmt.Sprintf("Import the existing configuration using workspace_id %q before managing it.", workspace))
	}
	if !resp.Diagnostics.HasError() {
		r.apply(ctx, workspace, plan, types.Object{}, &resp.State, &resp.Diagnostics)
	}
}

func (r *providerRoutingConfigResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var workspace types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("workspace_id"), &workspace)...)
	if resp.Diagnostics.HasError() {
		return
	}
	cfg := r.get(ctx, workspace.ValueString(), &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if cfg == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	value := routingValueFromAPI(ctx, resp.State.Schema.Type(), routingRowFromAPI(cfg, true, &resp.Diagnostics), &resp.Diagnostics)
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, value)...)
	}
}

func (r *providerRoutingConfigResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, prior types.Object
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if !resp.Diagnostics.HasError() {
		workspace := plan.Attributes()["workspace_id"].(types.String).ValueString()
		r.apply(ctx, workspace, plan, prior, &resp.State, &resp.Diagnostics)
	}
}

func (r *providerRoutingConfigResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var prior types.Object
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}
	updatedAt := routingUpdatedAt(prior, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	res, err := r.client.ProviderRouting.Delete(ctx, operations.DeleteProviderRoutingConfigRequest{
		WorkspaceID: prior.Attributes()["workspace_id"].(types.String).ValueString(), UpdatedAt: updatedAt,
	})
	if err != nil {
		routingCallError(ctx, "delete", err, &resp.Diagnostics)
	} else if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusNotFound {
		routingStatusError("delete", res.StatusCode, apiErrorMessageWithConflict(res.RawResponse, res.BadRequestResponse, res.ConflictResponse, res.ForbiddenResponse, res.NotFoundResponse, res.UnauthorizedResponse, res.InternalServerResponse), &resp.Diagnostics)
	}
}

func (r *providerRoutingConfigResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	var validationResp validator.StringResponse
	routingWorkspaceUUIDValidator.ValidateString(ctx, validator.StringRequest{Path: path.Root("workspace_id"), ConfigValue: types.StringValue(req.ID)}, &validationResp)
	resp.Diagnostics.Append(validationResp.Diagnostics...)
	if !resp.Diagnostics.HasError() {
		resource.ImportStatePassthroughID(ctx, path.Root("workspace_id"), req, resp)
	}
}

type routingEntry struct {
	Provider *string              `tfsdk:"provider" json:"provider,omitempty"`
	Type     *string              `tfsdk:"type" json:"type,omitempty"`
	Split    []routingSplitMember `tfsdk:"split" json:"split,omitempty"`
}

type routingSplitMember struct {
	Provider string `tfsdk:"provider" json:"provider"`
	Type     string `tfsdk:"type" json:"type"`
	Share    int64  `tfsdk:"share" json:"share"`
}

type routingOverrides struct {
	DefaultAction string            `tfsdk:"default_action" json:"default_action"`
	Fields        map[string]string `tfsdk:"fields" json:"fields"`
}

type routingEntriesValidator struct{}

func (routingEntriesValidator) Description(context.Context) string {
	return "Validates provider routes, traffic split shares, and route limits."
}

func (v routingEntriesValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (routingEntriesValidator) ValidateList(ctx context.Context, req validator.ListRequest, resp *validator.ListResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	entries := make([]*routingEntry, len(req.ConfigValue.Elements()))
	unknown := make(map[int]bool)
	for i, item := range req.ConfigValue.Elements() {
		value, err := item.ToTerraformValue(ctx)
		if err != nil {
			resp.Diagnostics.AddAttributeError(req.Path.AtListIndex(i), "Invalid provider routing entry", err.Error())
			continue
		}
		if !value.IsFullyKnown() {
			unknown[i] = true
			continue
		}
		if !item.IsNull() {
			entries[i] = &routingEntry{}
			resp.Diagnostics.Append(item.(types.Object).As(ctx, entries[i], basetypes.ObjectAsOptions{})...)
		}
	}
	if !resp.Diagnostics.HasError() {
		validateRoutingEntries(entries, unknown, req.Path, &resp.Diagnostics)
	}
}

func validateRoutingEntries(entries []*routingEntry, unknown map[int]bool, p path.Path, diags *diag.Diagnostics) {
	seen := make(map[[2]string]bool)
	add := func(provider, kind string, at path.Path) {
		key := [2]string{provider, kind}
		if seen[key] {
			diags.AddAttributeError(at, "Duplicate provider routing entry", "A provider and type pair can occur only once in a list, including split members.")
		}
		seen[key] = true
	}
	routes := 0
	for i, entry := range entries {
		if unknown[i] {
			continue
		}
		at := p.AtListIndex(i)
		switch {
		case entry != nil && entry.Split == nil && entry.Provider != nil && entry.Type != nil:
			routes++
			add(*entry.Provider, *entry.Type, at)
		case entry != nil && len(entry.Split) >= 2 && entry.Provider == nil && entry.Type == nil:
			routes += len(entry.Split)
			var total int64
			for j, member := range entry.Split {
				memberPath := at.AtName("split").AtListIndex(j)
				if member.Share < 1 || member.Share > 99 {
					diags.AddAttributeError(memberPath.AtName("share"), "Invalid traffic split share", "Use an integer from 1 to 99.")
					continue
				}
				total += member.Share
				add(member.Provider, member.Type, memberPath)
			}
			if total != 100 {
				diags.AddAttributeError(at.AtName("split"), "Traffic split shares must total 100", fmt.Sprintf("The shares total %d.", total))
			}
		default:
			diags.AddAttributeError(at, "Invalid provider routing entry", "Set provider and type for a single route, or set split with at least two members.")
		}
	}
	if routes > 8 {
		diags.AddAttributeError(p, "Too many provider routes", "A list can contain at most eight routes, counting each split member separately.")
	}
}

func routingPatch(ctx context.Context, plan, prior types.Object, diags *diag.Diagnostics) (shared.UpdateProviderRoutingConfigRequest, []string) {
	payload := map[string]any{}
	var nulls []string
	planned, previous := plan.Attributes(), prior.Attributes()
	for _, name := range []string{"default", "models", "request_overrides"} {
		value, old := planned[name], previous[name]
		if old != nil && value.Equal(old) {
			continue
		}
		if value.IsNull() {
			if old != nil && !old.IsNull() {
				nulls = append(nulls, name)
			}
			continue
		}
		switch name {
		case "default":
			var entries []*routingEntry
			diags.Append(value.(types.List).ElementsAs(ctx, &entries, false)...)
			validateRoutingEntries(entries, nil, path.Root(name), diags)
			payload[name] = entries
		case "models":
			var models map[string]struct {
				Entries []*routingEntry `tfsdk:"entries"`
			}
			diags.Append(value.(types.Map).ElementsAs(ctx, &models, false)...)
			lists := make(map[string][]*routingEntry, len(models))
			for model, config := range models {
				validateRoutingEntries(config.Entries, nil, path.Root(name).AtMapKey(model).AtName("entries"), diags)
				lists[model] = config.Entries
			}
			payload[name] = lists
		case "request_overrides":
			var overrides routingOverrides
			diags.Append(value.(types.Object).As(ctx, &overrides, basetypes.ObjectAsOptions{})...)
			for field := range overrides.Fields {
				if !containsOverrideField(field) {
					diags.AddAttributeError(path.Root(name).AtName("fields").AtMapKey(field), "Unsupported routing override field", fmt.Sprintf("Terraform supports %s.", strings.Join(routingOverrideFields, ", ")))
				}
			}
			payload[name] = overrides
		}
	}
	var body shared.UpdateProviderRoutingConfigRequest
	if diags.HasError() {
		return body, nil
	}
	encoded, err := json.Marshal(payload)
	if err == nil {
		err = json.Unmarshal(encoded, &body)
	}
	if err != nil {
		diags.AddError("Invalid provider routing configuration", err.Error())
	}
	body.UpdatedAt = routingUpdatedAt(prior, diags)
	return body, nulls
}

func containsOverrideField(field string) bool {
	for _, value := range routingOverrideFields {
		if value == field {
			return true
		}
	}
	return false
}

func routingUpdatedAt(prior types.Object, diags *diag.Diagnostics) *time.Time {
	if prior.IsNull() {
		return nil // Create has no concurrency token.
	}
	stamp := prior.Attributes()["updated_at"].(types.String).ValueString()
	parsed, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil {
		diags.AddError("Invalid provider routing timestamp", "Refresh Terraform state before changing the configuration. Expected an RFC 3339 updated_at value.")
		return nil
	}
	return &parsed
}

func (r *providerRoutingConfigResource) apply(ctx context.Context, workspace string, plan, prior types.Object, state *tfsdk.State, diags *diag.Diagnostics) {
	body, nulls := routingPatch(ctx, plan, prior, diags)
	if diags.HasError() {
		return
	}
	// After a failed create, the next apply must check for an existing config
	// again. After an ambiguous update, retrying with the old token can return
	// 409 even if the first request succeeded. Let Terraform refresh first.
	res, err := r.client.ProviderRouting.Update(
		explicitnull.WithFields(ctx, nulls...),
		operations.UpdateProviderRoutingConfigRequest{WorkspaceID: workspace, Body: body},
		operations.WithRetries(retry.Config{Strategy: "none"}),
	)
	if err != nil {
		routingCallError(ctx, "write", err, diags)
		return
	}
	if res.StatusCode != http.StatusOK || res.ProviderRoutingConfigResponse == nil {
		routingStatusError("write", res.StatusCode, apiErrorMessageWithConflict(res.RawResponse, res.BadRequestResponse, res.ConflictResponse, res.ForbiddenResponse, res.NotFoundResponse, res.UnauthorizedResponse, res.InternalServerResponse), diags)
		return
	}
	cfg := &res.ProviderRoutingConfigResponse.Data
	if value := routingValueFromAPI(ctx, state.Schema.Type(), routingRowFromAPI(cfg, true, diags), diags); !diags.HasError() {
		diags.Append(state.Set(ctx, value)...)
	}
}

// Reuse the configured SDK so routing requests use provider authentication and transport settings.
type routingClient struct{ client *sdk.OpenRouter }

func (r *routingClient) configure(data any, diags *diag.Diagnostics) {
	if data == nil {
		return
	}
	var ok bool
	r.client, ok = data.(*sdk.OpenRouter)
	if !ok {
		diags.AddError("Invalid provider configuration", fmt.Sprintf("Expected *sdk.OpenRouter, got %T.", data))
	}
}

func (r *routingClient) get(ctx context.Context, workspace string, diags *diag.Diagnostics) *shared.ProviderRoutingConfig {
	res, err := r.client.ProviderRouting.Get(ctx, operations.GetProviderRoutingConfigRequest{WorkspaceID: workspace})
	if err != nil {
		routingCallError(ctx, "read", err, diags)
		return nil
	}
	if res.StatusCode == http.StatusNotFound {
		return nil
	}
	if res.StatusCode != http.StatusOK || res.ProviderRoutingConfigResponse == nil {
		routingStatusError("read", res.StatusCode, apiErrorMessageWithForbidden(res.RawResponse, res.BadRequestResponse, res.ForbiddenResponse, res.NotFoundResponse, res.UnauthorizedResponse, res.InternalServerResponse), diags)
		return nil
	}
	return &res.ProviderRoutingConfigResponse.Data
}

func routingCallError(ctx context.Context, action string, err error, diags *diag.Diagnostics) {
	diags.AddError("Cannot "+action+" provider routing configuration", redactSensitiveValues(ctx, err.Error()))
}

func routingStatusError(action string, status int, message string, diags *diag.Diagnostics) {
	if status == http.StatusConflict {
		message += " Run terraform plan again to refresh the configuration before retrying."
	}
	diags.AddError("Cannot "+action+" provider routing configuration", fmt.Sprintf("API returned %d %s: %s", status, http.StatusText(status), message))
}
