package provider

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestRoutingPatchRejectsUnsupportedOverrideKey(t *testing.T) {
	ctx := context.Background()
	schema := routingResourceSchema()
	attrTypes := schema.Type().(types.ObjectType).AttrTypes

	fields, diags := types.MapValue(types.StringType, map[string]attr.Value{
		"provider.unsupported": types.StringValue("reject"),
	})
	if diags.HasError() {
		t.Fatalf("unexpected field map diagnostics: %v", diags)
	}
	overrides, diags := types.ObjectValue(routingOverridesType.AttrTypes, map[string]attr.Value{
		"default_action": types.StringValue("ignore"),
		"fields":         fields,
	})
	if diags.HasError() {
		t.Fatalf("unexpected overrides diagnostics: %v", diags)
	}
	plan, diags := types.ObjectValue(attrTypes, map[string]attr.Value{
		"workspace_id":       types.StringValue("550e8400-e29b-41d4-a716-446655440000"),
		"default":            types.ListNull(routingEntriesType.ElemType),
		"models":             types.MapNull(routingModelsType.ElemType),
		"request_overrides":  overrides,
		"id":                 types.StringUnknown(),
		"created_at":         types.StringUnknown(),
		"updated_at":         types.StringUnknown(),
		"problems":           types.ListNull(routingProblemType),
		"problems_truncated": types.BoolUnknown(),
	})
	if diags.HasError() {
		t.Fatalf("unexpected plan diagnostics: %v", diags)
	}

	var patchDiags diag.Diagnostics
	_, nulls := routingPatch(ctx, plan, types.ObjectNull(attrTypes), &patchDiags)
	if !patchDiags.HasError() {
		t.Fatal("expected unsupported override field diagnostic, got none")
	}
	if len(nulls) != 0 {
		t.Fatalf("unexpected null fields: %v", nulls)
	}
	for _, d := range patchDiags.Errors() {
		if strings.Contains(d.Summary(), "Unsupported routing override field") {
			return
		}
	}
	t.Fatalf("expected Unsupported routing override field error, got %v", patchDiags.Errors())
}
