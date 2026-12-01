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
// default, because an Optional+Computed list plans as the state snapshot taken
// before the apply, so a list the configuration never named still travels. That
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
