package provider

//lint:file-ignore U1000 Called only from persistent edits to the generated guardrail policy resources, which the generator lints before applying them.

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	tfsdk "github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// omitUnconfiguredSubjectLists drops both subject lists from a policy update
// when the configuration names neither of them.
//
// The update route has three cases, all confirmed against the live API on
// 2026-12-01: a body naming neither list keeps the stored assignments, a body
// naming both replaces them, and a body naming exactly one is refused with 400
// `Invalid guardrail policy request`. The provider gets the first case wrong by
// default, because merge fills an Optional+Computed list from state before the
// write, so a list the configuration never named still travels. That
// is what re-assigns a subject in an apply that also removed the assignment:
// Terraform destroys the assignment first, and the update that follows carries
// the list the plan read.
//
// The other two cases are left as the generated request builder writes them: a
// configured list travels, and the list beside it travels from state, because
// the route refuses a body that names only one.
func omitUnconfiguredSubjectLists(ctx context.Context, config tfsdk.Config, memberIDs, apiKeyHashes *[]string) diag.Diagnostics {
	var members, keys types.List
	var diags diag.Diagnostics

	diags.Append(config.GetAttribute(ctx, path.Root("member_ids"), &members)...)
	diags.Append(config.GetAttribute(ctx, path.Root("api_key_hashes"), &keys)...)
	if diags.HasError() {
		return diags
	}

	if members.IsNull() && keys.IsNull() {
		*memberIDs = nil
		*apiKeyHashes = nil
	}

	return diags
}

// keepAssignmentOrder preserves the state's ordering of member_ids or
// api_key_hashes when a policy read returns the same assignments in a
// different order. Keep the API result on import or actual membership drift.
func keepAssignmentOrder(prior, refreshed []types.String) []types.String {
	if len(prior) != len(refreshed) || equalStringLists(prior, refreshed) {
		return refreshed
	}

	// Count occurrences so a duplicate cannot hide a missing assignment.
	counts := make(map[string]int, len(prior))
	for _, id := range prior {
		if id.IsNull() || id.IsUnknown() {
			return refreshed
		}
		counts[id.ValueString()]++
	}
	for _, id := range refreshed {
		if id.IsNull() || id.IsUnknown() || counts[id.ValueString()] == 0 {
			return refreshed
		}
		counts[id.ValueString()]--
	}
	return prior
}
