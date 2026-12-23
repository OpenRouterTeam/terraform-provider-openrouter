package acceptance

// Offline coverage for openrouter_guardrail_policy_capacity, on the stub in
// guardrail_policy_stub_test.go.
//
// The live suite cannot exercise these routes: they are an Enterprise private
// beta, and the test org does not hold the entitlement, so every capacity route
// answers 403 there. What this locks down:
//
//   - a configuration that sets models_enum validates. The generated
//     ConflictsWith validator on models_enum names a sibling that does not
//     exist, so every such configuration failed with "Invalid Path Expression
//     for Schema"; the fix is a persistent edit on a generated line, and only a
//     test notices a regeneration that drops it.
//   - both forms of models reach the wire as the union the route takes: the
//     string "all" or a list of slugs.
//   - create, update, import by <workspace_id>/<policy_id> and destroy work
//     with an organization key, which has to name the workspace.
//   - the same lifecycle works without workspace_id, and imports by the policy
//     id alone, for a workspace-scoped key.
//   - the private-beta 403 reaches the user with the route's message, rather
//     than a bare status code.
//
// Run: go test ./internal/acceptance -run TestStubGuardrailPolicyCapacity -v

import (
	"fmt"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// capacityPolicyAttrs is a capacity config with one limit of each models form.
const capacityPolicyAttrs = `
  config = {
    bucket_by = ["member", "model"]
    limits = [
      { unit = "tokens", limit = 100000, models = { models_enum = "all" } },
      { unit = "requests", limit = 60, models = { array_of_str = ["openai/gpt-4o"] } },
    ]
  }
`

// capacityPolicyConfig renders a capacity policy for an organization key.
func capacityPolicyConfig(serverURL, name string) string {
	return guardrailPolicyStubConfig(serverURL, "capacity", "rate_limit", capacityPolicyAttrs+fmt.Sprintf(`
  name         = %q
  workspace_id = %q
`, name, stubWorkspaceID))
}

// capacityLimitModels reports the models value of each limit in a request body.
func capacityLimitModels(t *testing.T, body map[string]any) []any {
	t.Helper()
	cfg, _ := body["config"].(map[string]any)
	limits, _ := cfg["limits"].([]any)
	var models []any
	for _, l := range limits {
		limit, _ := l.(map[string]any)
		models = append(models, limit["models"])
	}
	return models
}

func TestStubGuardrailPolicyCapacityLifecycle(t *testing.T) {
	t.Setenv("TF_ACC", "1")

	srv, stub := newOrgKeyGuardrailPolicyStub(t)
	const res = "openrouter_guardrail_policy_capacity.test"
	wantModels := []any{"all", []any{"openai/gpt-4o"}}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: capacityPolicyConfig(srv.URL, "stub capacity policy"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "id", stubPolicyID),
					resource.TestCheckResourceAttr(res, "policy_type", "rate_limit"),
					resource.TestCheckResourceAttr(res, "config.limits.0.models.models_enum", "all"),
					resource.TestCheckResourceAttr(res, "config.limits.1.models.array_of_str.0", "openai/gpt-4o"),
				),
			},
			{
				Config: capacityPolicyConfig(srv.URL, "renamed capacity policy"),
				Check:  resource.TestCheckResourceAttr(res, "name", "renamed capacity policy"),
			},
			{
				ResourceName:      res,
				ImportState:       true,
				ImportStateId:     stubWorkspaceID + "/" + stubPolicyID,
				ImportStateVerify: true,
			},
		},
	})

	created := stub.lastCreate(t, "capacity")
	if got := created["policy_type"]; got != "rate_limit" {
		t.Errorf("create sent policy_type=%v, want %q", got, "rate_limit")
	}
	if got := created["workspace_id"]; got != stubWorkspaceID {
		t.Errorf("create sent workspace_id=%v, want %q", got, stubWorkspaceID)
	}
	if got := capacityLimitModels(t, created); !reflect.DeepEqual(got, wantModels) {
		t.Errorf("create sent models %v, want %v", got, wantModels)
	}
	// The route replaces the config, so a rename has to carry both limits.
	if got := capacityLimitModels(t, stub.lastUpdate(t, "capacity")); !reflect.DeepEqual(got, wantModels) {
		t.Errorf("update sent models %v, want %v", got, wantModels)
	}
	if got := stub.deleteCount("capacity"); got == 0 {
		t.Error("destroy sent no DELETE to the stub, so the policy was never destroyed")
	}
}

// A workspace-scoped key omits workspace_id. No request may then carry an empty
// one, which the route refuses as an invalid UUID.
func TestStubGuardrailPolicyCapacityWithoutWorkspaceID(t *testing.T) {
	t.Setenv("TF_ACC", "1")

	srv, stub := newGuardrailPolicyStub(t)
	const res = "openrouter_guardrail_policy_capacity.test"
	config := func(name string) string {
		return guardrailPolicyStubConfig(srv.URL, "capacity", "rate_limit",
			capacityPolicyAttrs+fmt.Sprintf("  name = %q\n", name))
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: config("stub capacity policy"),
				Check:  resource.TestCheckNoResourceAttr(res, "workspace_id"),
			},
			{
				Config: config("renamed capacity policy"),
				Check:  resource.TestCheckResourceAttr(res, "name", "renamed capacity policy"),
			},
			{
				ResourceName:      res,
				ImportState:       true,
				ImportStateId:     stubPolicyID,
				ImportStateVerify: true,
			},
		},
	})

	for what, body := range map[string]map[string]any{
		"create": stub.lastCreate(t, "capacity"),
		"update": stub.lastUpdate(t, "capacity"),
	} {
		if got, present := body["workspace_id"]; present {
			t.Errorf("%s sent workspace_id=%v, want it omitted", what, got)
		}
	}
	if got := stub.deleteCount("capacity"); got == 0 {
		t.Error("destroy sent no DELETE to the stub, so the policy was never destroyed")
	}
	stub.mu.Lock()
	defer stub.mu.Unlock()
	for _, q := range append(append([]url.Values(nil), stub.getQueries...), stub.deleteQueries...) {
		if q.Has("workspace_id") {
			t.Errorf("a read or delete sent workspace_id=%q, want it omitted", q.Get("workspace_id"))
		}
	}
}

func TestStubGuardrailPolicyCapacityForbiddenShowsTheRouteMessage(t *testing.T) {
	t.Setenv("TF_ACC", "1")

	srv, stub := newOrgKeyGuardrailPolicyStub(t)
	stub.capacityForbidden = true

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: capacityPolicyConfig(srv.URL, "stub capacity policy"),
				// Terraform wraps the diagnostic, so any run of whitespace matches.
				ExpectError: regexp.MustCompile(strings.ReplaceAll(regexp.QuoteMeta(capacityNotEnabledMessage), " ", `\s+`)),
			},
		},
	})
}
