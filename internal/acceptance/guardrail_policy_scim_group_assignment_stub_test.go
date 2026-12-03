package acceptance

// Offline stub acceptance tests for:
// - resource openrouter_guardrail_policy_scim_group_assignment
// - data.openrouter_guardrail_policy_scim_group_assignments
// - data.openrouter_guardrail_policy_scim_group_assignment
// - data.openrouter_guardrail_policy_scim_group_opt_outs
//
// Run: go test ./internal/acceptance -run "TestStubGuardrailPolicyScimGroup" -v

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

type scimGuardrailAssignmentStub struct {
	mu              sync.Mutex
	capacityEnabled bool
	assignments     map[string]map[string]any
	optOuts         map[string][]map[string]any
	lastPatchKeys   map[string]bool
	lastPatchBody   map[string]any
}

func newScimGuardrailAssignmentStub(t *testing.T) (*httptest.Server, *scimGuardrailAssignmentStub) {
	t.Helper()
	s := &scimGuardrailAssignmentStub{
		capacityEnabled: false,
		assignments: map[string]map[string]any{
			"sgm_stub_1": {
				"scim_group_mapping_id": "sgm_stub_1",
				"scim_group_id":         "group_stub_1",
				"workspace_id":          "ws_stub_1",
				"budget":                nil,
				"model_availability":    nil,
				"moderation":            nil,
				"rate_limit":            nil,
			},
		},
		optOuts: map[string][]map[string]any{
			"sgm_stub_1": {
				{
					"user_id":     "user_stub_1",
					"policy_type": "budget",
				},
			},
		},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/guardrails/policies/assignments/scim-groups", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		s.mu.Lock()
		items := make([]map[string]any, 0, len(s.assignments))
		for _, a := range s.assignments {
			cp := make(map[string]any, len(a))
			for k, v := range a {
				cp[k] = v
			}
			items = append(items, cp)
		}
		s.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{"data": items})
	})

	mux.HandleFunc("/guardrails/policies/assignments/scim-groups/", func(w http.ResponseWriter, r *http.Request) {
		rest := strings.TrimPrefix(r.URL.Path, "/guardrails/policies/assignments/scim-groups/")
		if strings.HasSuffix(rest, "/opt-outs") {
			if r.Method != http.MethodGet {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			mappingID := strings.TrimSuffix(rest, "/opt-outs")
			s.mu.Lock()
			_, ok := s.assignments[mappingID]
			items := s.optOuts[mappingID]
			s.mu.Unlock()
			if !ok {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":{"code":404,"message":"SCIM group mapping not found"}}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{"data": items})
			return
		}

		mappingID := rest
		s.mu.Lock()
		defer s.mu.Unlock()

		existing, ok := s.assignments[mappingID]
		if !ok {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":404,"message":"SCIM group mapping not found"}}`))
			return
		}

		switch r.Method {
		case http.MethodGet:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{"data": existing})

		case http.MethodPatch:
			raw, _ := io.ReadAll(r.Body)
			var body map[string]any
			if err := json.Unmarshal(raw, &body); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			keys := make(map[string]bool, len(body))
			for k := range body {
				keys[k] = true
			}
			s.lastPatchKeys = keys
			s.lastPatchBody = body

			if keys["rate_limit"] && !s.capacityEnabled {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"error":{"code":403,"message":"Capacity policies are only available to Enterprise customers in the private beta."}}`))
				return
			}

			for _, field := range []string{"budget", "model_availability", "moderation", "rate_limit"} {
				if val, present := body[field]; present {
					existing[field] = val
				}
			}

			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{"data": existing})

		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, s
}

func TestStubGuardrailPolicyScimGroupAssignmentLifecycleAndDataSources(t *testing.T) {
	t.Setenv("TF_ACC", "1")
	srv, stub := newScimGuardrailAssignmentStub(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			// Create with budget + moderation (rate_limit omitted so non-capacity orgs succeed).
			{
				Config: fmt.Sprintf(`
provider "openrouter" {
  api_key    = "sk-or-mgmt-stub"
  server_url = %q
}

resource "openrouter_guardrail_policy_scim_group_assignment" "eng" {
  mapping_id = "sgm_stub_1"
  budget     = "11111111-1111-1111-1111-111111111111"
  moderation = "22222222-2222-2222-2222-222222222222"
}

data "openrouter_guardrail_policy_scim_group_assignments" "all" {
  depends_on = [openrouter_guardrail_policy_scim_group_assignment.eng]
}

data "openrouter_guardrail_policy_scim_group_assignment" "one" {
  mapping_id = openrouter_guardrail_policy_scim_group_assignment.eng.mapping_id
}

data "openrouter_guardrail_policy_scim_group_opt_outs" "one" {
  mapping_id = openrouter_guardrail_policy_scim_group_assignment.eng.mapping_id
}
`, srv.URL),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("openrouter_guardrail_policy_scim_group_assignment.eng", "id", "sgm_stub_1"),
					resource.TestCheckResourceAttr("openrouter_guardrail_policy_scim_group_assignment.eng", "scim_group_id", "group_stub_1"),
					resource.TestCheckResourceAttr("openrouter_guardrail_policy_scim_group_assignment.eng", "workspace_id", "ws_stub_1"),
					resource.TestCheckResourceAttr("openrouter_guardrail_policy_scim_group_assignment.eng", "budget", "11111111-1111-1111-1111-111111111111"),
					resource.TestCheckResourceAttr("openrouter_guardrail_policy_scim_group_assignment.eng", "moderation", "22222222-2222-2222-2222-222222222222"),
					resource.TestCheckNoResourceAttr("openrouter_guardrail_policy_scim_group_assignment.eng", "model_availability"),
					resource.TestCheckNoResourceAttr("openrouter_guardrail_policy_scim_group_assignment.eng", "rate_limit"),
					resource.TestCheckResourceAttr("data.openrouter_guardrail_policy_scim_group_assignments.all", "data.#", "1"),
					resource.TestCheckResourceAttr("data.openrouter_guardrail_policy_scim_group_assignments.all", "data.0.budget", "11111111-1111-1111-1111-111111111111"),
					resource.TestCheckResourceAttr("data.openrouter_guardrail_policy_scim_group_assignment.one", "data.budget", "11111111-1111-1111-1111-111111111111"),
					resource.TestCheckResourceAttr("data.openrouter_guardrail_policy_scim_group_opt_outs.one", "data.#", "1"),
					resource.TestCheckResourceAttr("data.openrouter_guardrail_policy_scim_group_opt_outs.one", "data.0.user_id", "user_stub_1"),
					resource.TestCheckResourceAttr("data.openrouter_guardrail_policy_scim_group_opt_outs.one", "data.0.policy_type", "budget"),
				),
			},
			{
				ResourceName:      "openrouter_guardrail_policy_scim_group_assignment.eng",
				ImportState:       true,
				ImportStateVerify: true,
			},
			// Update: remove moderation (must send explicit null) and attach model_availability.
			{
				Config: fmt.Sprintf(`
provider "openrouter" {
  api_key    = "sk-or-mgmt-stub"
  server_url = %q
}

resource "openrouter_guardrail_policy_scim_group_assignment" "eng" {
  mapping_id         = "sgm_stub_1"
  budget             = "11111111-1111-1111-1111-111111111111"
  model_availability = "33333333-3333-3333-3333-333333333333"
}
`, srv.URL),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("openrouter_guardrail_policy_scim_group_assignment.eng", "budget", "11111111-1111-1111-1111-111111111111"),
					resource.TestCheckResourceAttr("openrouter_guardrail_policy_scim_group_assignment.eng", "model_availability", "33333333-3333-3333-3333-333333333333"),
					resource.TestCheckNoResourceAttr("openrouter_guardrail_policy_scim_group_assignment.eng", "moderation"),
				),
			},
		},
	})

	stub.mu.Lock()
	defer stub.mu.Unlock()
	// After destroy, budget, model_availability, and moderation must all be cleared to nil,
	// and rate_limit must never have been sent.
	got := stub.assignments["sgm_stub_1"]
	for _, field := range []string{"budget", "model_availability", "moderation"} {
		if got[field] != nil {
			t.Fatalf("expected %s to be cleared on destroy, got %v", field, got[field])
		}
	}
	if stub.lastPatchKeys["rate_limit"] {
		t.Fatalf("expected rate_limit to stay omitted when not configured")
	}
}

func TestStubGuardrailPolicyScimGroupAssignmentRateLimitForbidden(t *testing.T) {
	t.Setenv("TF_ACC", "1")
	srv, _ := newScimGuardrailAssignmentStub(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
provider "openrouter" {
  api_key    = "sk-or-mgmt-stub"
  server_url = %q
}

resource "openrouter_guardrail_policy_scim_group_assignment" "eng" {
  mapping_id = "sgm_stub_1"
  rate_limit = "44444444-4444-4444-4444-444444444444"
}
`, srv.URL),
				ExpectError: regexp.MustCompile(`Capacity policies are only available`),
			},
		},
	})
}
