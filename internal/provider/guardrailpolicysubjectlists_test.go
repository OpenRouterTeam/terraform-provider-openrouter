package provider

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestKeepAssignmentOrder(t *testing.T) {
	a := types.StringValue("a")
	for _, tt := range []struct {
		name                   string
		prior, refreshed, want []types.String
	}{
		{"same order", strs("b", "a"), strs("b", "a"), strs("b", "a")},
		{"permutation", strs("c", "a", "b"), strs("a", "b", "c"), strs("c", "a", "b")},
		{"added", strs("b"), strs("a", "b"), strs("a", "b")},
		{"removed", strs("b", "a"), strs("a"), strs("a")},
		{"replaced", strs("b", "a"), strs("c", "b"), strs("c", "b")},
		{"same duplicates", strs("b", "a", "b"), strs("b", "b", "a"), strs("b", "a", "b")},
		{"different duplicates", strs("a", "b", "b"), strs("b", "a", "a"), strs("b", "a", "a")},
		{"import", nil, strs("b", "a"), strs("b", "a")},
		{"cleared", strs("a"), strs(), strs()},
		{"nil becomes empty", nil, strs(), strs()},
		{"empty becomes nil", strs(), nil, nil},
		{"unknown in state", []types.String{types.StringUnknown(), a}, strs("a", ""), strs("a", "")},
		{"null in state", []types.String{types.StringNull(), a}, strs("a", ""), strs("a", "")},
		{"unknown in response", strs("", "a"), []types.String{a, types.StringUnknown()}, []types.String{a, types.StringUnknown()}},
		{"null in response", strs("", "a"), []types.String{a, types.StringNull()}, []types.String{a, types.StringNull()}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := keepAssignmentOrder(tt.prior, tt.refreshed)
			if !equalStringLists(got, tt.want) || (got == nil) != (tt.want == nil) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}
