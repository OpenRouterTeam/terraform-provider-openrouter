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
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

type scimGuardrailAssignmentStub struct {
	mu              sync.Mutex
	capacityEnabled bool
	assignments     map[string]map[string]any
	optOuts         map[string][]map[string]any
	lastPatchKeys   map[string]bool
	lastPatchBody   map[string]any
	patchCount      int

	// guardrailsUnavailable makes the single-assignment route answer 404, as
	// these routes do for an organization without the guardrails backend, while
	// the mapping and its assignment stay in place.
	guardrailsUnavailable bool

	// patchUnavailable does the same for PATCH alone. Terraform refreshes
	// before it destroys, so the read has to succeed for a destroy to reach
	// Delete at all.
	patchUnavailable bool

	// deleteMappingOnPatch deletes the mapping just before the next PATCH is
	// handled, as a mapping removed between refresh and apply would be.
	deleteMappingOnPatch bool

	// ignoreRateLimitClear answers 200 to a PATCH that sends "rate_limit": null
	// but keeps the stored capacity policy, as an API that failed to apply the
	// clear would.
	ignoreRateLimitClear bool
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

		if s.guardrailsUnavailable || (r.Method == http.MethodPatch && s.patchUnavailable) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":404,"message":"Resource not found"}}`))
			return
		}
		if r.Method == http.MethodPatch && s.deleteMappingOnPatch {
			delete(s.assignments, mappingID)
			s.deleteMappingOnPatch = false
		}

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
			s.patchCount++

			if keys["rate_limit"] && !s.capacityEnabled {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"error":{"code":403,"message":"Capacity policies are only available to Enterprise customers in the private beta."}}`))
				return
			}

			for _, field := range []string{"budget", "model_availability", "moderation", "rate_limit"} {
				if val, present := body[field]; present {
					if field == "rate_limit" && val == nil && s.ignoreRateLimitClear {
						continue
					}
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

	// The SCIM group-mapping route is not served by the guardrails backend, so
	// it keeps answering while guardrailsUnavailable is set. A mapping exists for
	// as long as its assignment entry does.
	mux.HandleFunc("/scim/group-mappings/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		mappingID := strings.TrimPrefix(r.URL.Path, "/scim/group-mappings/")
		s.mu.Lock()
		a, ok := s.assignments[mappingID]
		var groupID, workspaceID any
		if ok {
			groupID, workspaceID = a["scim_group_id"], a["workspace_id"]
		}
		s.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":404,"message":"SCIM group mapping not found"}}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
			"id":              mappingID,
			"organization_id": "org_stub",
			"scim_group_id":   groupID,
			"workspace_id":    workspaceID,
			"role":            "member",
			"created_at":      "2026-11-02T00:00:00Z",
			"updated_at":      "2026-11-02T00:00:00Z",
		}})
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
					resource.TestCheckResourceAttr("data.openrouter_guardrail_policy_scim_group_assignment.one", "budget", "11111111-1111-1111-1111-111111111111"),
					resource.TestCheckResourceAttr("data.openrouter_guardrail_policy_scim_group_assignment.one", "scim_group_id", "group_stub_1"),
					resource.TestCheckResourceAttr("data.openrouter_guardrail_policy_scim_group_assignment.one", "workspace_id", "ws_stub_1"),
					resource.TestCheckNoResourceAttr("data.openrouter_guardrail_policy_scim_group_assignment.one", "data.budget"),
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

func TestStubGuardrailPolicyScimGroupAssignmentRateLimitOwnership(t *testing.T) {
	t.Setenv("TF_ACC", "1")
	srv, stub := newScimGuardrailAssignmentStub(t)
	stub.capacityEnabled = true
	stub.assignments["sgm_stub_1"]["rate_limit"] = "99999999-9999-9999-9999-999999999999"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			// 1. Create with rate_limit omitted while an out-of-band capacity policy exists.
			{
				Config: fmt.Sprintf(`
provider "openrouter" {
  api_key    = "sk-or-mgmt-stub"
  server_url = %q
}

resource "openrouter_guardrail_policy_scim_group_assignment" "eng" {
  mapping_id = "sgm_stub_1"
  budget     = "11111111-1111-1111-1111-111111111111"
}
`, srv.URL),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("openrouter_guardrail_policy_scim_group_assignment.eng", "budget", "11111111-1111-1111-1111-111111111111"),
					resource.TestCheckNoResourceAttr("openrouter_guardrail_policy_scim_group_assignment.eng", "rate_limit"),
					func(_ *terraform.State) error {
						stub.mu.Lock()
						defer stub.mu.Unlock()
						if got := stub.assignments["sgm_stub_1"]["rate_limit"]; got != "99999999-9999-9999-9999-999999999999" {
							return fmt.Errorf("expected out-of-band rate_limit to be preserved on create, got %v", got)
						}
						return nil
					},
				),
			},
			// 2. Refresh + update budget with rate_limit still omitted; out-of-band policy must survive.
			{
				Config: fmt.Sprintf(`
provider "openrouter" {
  api_key    = "sk-or-mgmt-stub"
  server_url = %q
}

resource "openrouter_guardrail_policy_scim_group_assignment" "eng" {
  mapping_id = "sgm_stub_1"
  budget     = "22222222-2222-2222-2222-222222222222"
}
`, srv.URL),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("openrouter_guardrail_policy_scim_group_assignment.eng", "budget", "22222222-2222-2222-2222-222222222222"),
					resource.TestCheckNoResourceAttr("openrouter_guardrail_policy_scim_group_assignment.eng", "rate_limit"),
					func(_ *terraform.State) error {
						stub.mu.Lock()
						defer stub.mu.Unlock()
						if got := stub.assignments["sgm_stub_1"]["rate_limit"]; got != "99999999-9999-9999-9999-999999999999" {
							return fmt.Errorf("expected out-of-band rate_limit to be preserved on update, got %v", got)
						}
						return nil
					},
				),
			},
			// 3. Opt in to managing rate_limit in Terraform.
			{
				Config: fmt.Sprintf(`
provider "openrouter" {
  api_key    = "sk-or-mgmt-stub"
  server_url = %q
}

resource "openrouter_guardrail_policy_scim_group_assignment" "eng" {
  mapping_id = "sgm_stub_1"
  budget     = "22222222-2222-2222-2222-222222222222"
  rate_limit = "44444444-4444-4444-4444-444444444444"
}
`, srv.URL),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("openrouter_guardrail_policy_scim_group_assignment.eng", "rate_limit", "44444444-4444-4444-4444-444444444444"),
				),
			},
			// 4. Import adopts the non-null rate_limit into state.
			{
				ResourceName:      "openrouter_guardrail_policy_scim_group_assignment.eng",
				ImportState:       true,
				ImportStateVerify: true,
			},
			// 5. Removing a Terraform-managed rate_limit clears it with explicit null.
			{
				Config: fmt.Sprintf(`
provider "openrouter" {
  api_key    = "sk-or-mgmt-stub"
  server_url = %q
}

resource "openrouter_guardrail_policy_scim_group_assignment" "eng" {
  mapping_id = "sgm_stub_1"
  budget     = "22222222-2222-2222-2222-222222222222"
}
`, srv.URL),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr("openrouter_guardrail_policy_scim_group_assignment.eng", "rate_limit"),
					func(_ *terraform.State) error {
						stub.mu.Lock()
						defer stub.mu.Unlock()
						if got := stub.assignments["sgm_stub_1"]["rate_limit"]; got != nil {
							return fmt.Errorf("expected removing Terraform-managed rate_limit to clear it, got %v", got)
						}
						// Set an out-of-band rate_limit before final destroy to prove destroy preserves it.
						stub.assignments["sgm_stub_1"]["rate_limit"] = "88888888-8888-8888-8888-888888888888"
						return nil
					},
				),
			},
		},
	})

	stub.mu.Lock()
	defer stub.mu.Unlock()
	if got := stub.assignments["sgm_stub_1"]["rate_limit"]; got != "88888888-8888-8888-8888-888888888888" {
		t.Fatalf("expected destroy with unmanaged rate_limit to preserve out-of-band policy, got %v", got)
	}
	if got := stub.assignments["sgm_stub_1"]["budget"]; got != nil {
		t.Fatalf("expected destroy to clear budget, got %v", got)
	}
}

func scimGuardrailAssignmentConfig(serverURL string, withResource bool) string {
	cfg := fmt.Sprintf(`
provider "openrouter" {
  api_key    = "sk-or-mgmt-stub"
  server_url = %q
}
`, serverURL)
	if withResource {
		cfg += `
resource "openrouter_guardrail_policy_scim_group_assignment" "eng" {
  mapping_id = "sgm_stub_1"
  budget     = "11111111-1111-1111-1111-111111111111"
}
`
	}
	return cfg
}

// A 404 from the assignment route while the mapping still exists is an
// unavailable route, not a removed assignment. Reading it as absence would drop
// the resource from state on refresh, and the next plan would re-create it.
func TestStubGuardrailPolicyScimGroupAssignmentRead404IsNotAbsence(t *testing.T) {
	t.Setenv("TF_ACC", "1")
	srv, stub := newScimGuardrailAssignmentStub(t)
	cfg := scimGuardrailAssignmentConfig(srv.URL, true)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: cfg},
			{
				// Terraform refreshes before it plans, so this 404 lands on the
				// read that decides whether the resource is still there.
				PreConfig: func() {
					stub.mu.Lock()
					stub.guardrailsUnavailable = true
					stub.mu.Unlock()
				},
				Config:      cfg,
				ExpectError: regexp.MustCompile(`SCIM group mapping "sgm_stub_1" still exists`),
			},
			{
				// Once the route answers again the resource is still in state,
				// so nothing is planned: the create's PATCH is the only one.
				PreConfig: func() {
					stub.mu.Lock()
					stub.guardrailsUnavailable = false
					stub.mu.Unlock()
				},
				Config: cfg,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("openrouter_guardrail_policy_scim_group_assignment.eng", "budget", "11111111-1111-1111-1111-111111111111"),
					func(_ *terraform.State) error {
						stub.mu.Lock()
						defer stub.mu.Unlock()
						if stub.patchCount != 1 {
							return fmt.Errorf("want only the create's PATCH, got %d", stub.patchCount)
						}
						return nil
					},
				),
			},
		},
	})
}

// A 404 from the PATCH that clears the policies on destroy, while the mapping
// still exists, must fail the destroy: reporting success would leave the
// policies attached to the group's members with nothing in state to manage them.
func TestStubGuardrailPolicyScimGroupAssignmentDelete404IsNotAbsence(t *testing.T) {
	t.Setenv("TF_ACC", "1")
	srv, stub := newScimGuardrailAssignmentStub(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: scimGuardrailAssignmentConfig(srv.URL, true)},
			{
				PreConfig: func() {
					stub.mu.Lock()
					stub.patchUnavailable = true
					stub.mu.Unlock()
				},
				Config:      scimGuardrailAssignmentConfig(srv.URL, false),
				ExpectError: regexp.MustCompile(`SCIM group mapping "sgm_stub_1" still exists`),
			},
			{
				// The refused destroy left the policy attached; once the route
				// answers again, the destroy that is still pending clears it.
				PreConfig: func() {
					stub.mu.Lock()
					defer stub.mu.Unlock()
					if got := stub.assignments["sgm_stub_1"]["budget"]; got == nil {
						t.Errorf("want the budget still attached after the refused destroy, got nil")
					}
					stub.patchUnavailable = false
				},
				Config: scimGuardrailAssignmentConfig(srv.URL, false),
				Check: func(_ *terraform.State) error {
					stub.mu.Lock()
					defer stub.mu.Unlock()
					if got := stub.assignments["sgm_stub_1"]["budget"]; got != nil {
						return fmt.Errorf("want the budget cleared by the destroy, got %v", got)
					}
					return nil
				},
			},
		},
	})
}

// When the mapping itself is gone, the assignment is gone with it: a refresh
// drops the resource from state and a destroy succeeds.
func TestStubGuardrailPolicyScimGroupAssignmentMappingGoneIsAbsence(t *testing.T) {
	t.Setenv("TF_ACC", "1")

	t.Run("read", func(t *testing.T) {
		srv, stub := newScimGuardrailAssignmentStub(t)
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: protoV6ProviderFactories(),
			Steps: []resource.TestStep{
				{Config: scimGuardrailAssignmentConfig(srv.URL, true)},
				{
					// Removing the resource from configuration as well means a
					// refresh that kept it would plan a destroy, whose PATCH
					// would 404 and fail the step.
					PreConfig: func() {
						stub.mu.Lock()
						delete(stub.assignments, "sgm_stub_1")
						stub.mu.Unlock()
					},
					Config: scimGuardrailAssignmentConfig(srv.URL, false),
				},
			},
		})
	})

	t.Run("delete", func(t *testing.T) {
		srv, stub := newScimGuardrailAssignmentStub(t)
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: protoV6ProviderFactories(),
			Steps: []resource.TestStep{
				{Config: scimGuardrailAssignmentConfig(srv.URL, true)},
				{
					// The mapping disappears between refresh and the destroy's
					// PATCH, which answers 404; the mapping route confirms it.
					PreConfig: func() {
						stub.mu.Lock()
						stub.deleteMappingOnPatch = true
						stub.mu.Unlock()
					},
					Config: scimGuardrailAssignmentConfig(srv.URL, false),
				},
			},
		})
	})
}

// When a Terraform-managed rate_limit is removed, the update must read back what
// the API returned rather than record null on faith. If the clear did not take,
// Terraform has to report it instead of storing a state that hides the policy.
func TestStubGuardrailPolicyScimGroupAssignmentRateLimitClearNotApplied(t *testing.T) {
	t.Setenv("TF_ACC", "1")
	srv, stub := newScimGuardrailAssignmentStub(t)
	stub.capacityEnabled = true

	withRateLimit := fmt.Sprintf(`
provider "openrouter" {
  api_key    = "sk-or-mgmt-stub"
  server_url = %q
}

resource "openrouter_guardrail_policy_scim_group_assignment" "eng" {
  mapping_id = "sgm_stub_1"
  rate_limit = "44444444-4444-4444-4444-444444444444"
}
`, srv.URL)
	withoutRateLimit := fmt.Sprintf(`
provider "openrouter" {
  api_key    = "sk-or-mgmt-stub"
  server_url = %q
}

resource "openrouter_guardrail_policy_scim_group_assignment" "eng" {
  mapping_id = "sgm_stub_1"
}
`, srv.URL)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: withRateLimit,
				Check:  resource.TestCheckResourceAttr("openrouter_guardrail_policy_scim_group_assignment.eng", "rate_limit", "44444444-4444-4444-4444-444444444444"),
			},
			{
				PreConfig: func() {
					stub.mu.Lock()
					stub.ignoreRateLimitClear = true
					stub.mu.Unlock()
				},
				Config:      withoutRateLimit,
				ExpectError: regexp.MustCompile(`inconsistent result after apply`),
			},
			{
				// State kept the value the API still holds, so the same
				// configuration plans the clear again, and this time it applies.
				PreConfig: func() {
					stub.mu.Lock()
					stub.ignoreRateLimitClear = false
					stub.mu.Unlock()
				},
				Config: withoutRateLimit,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr("openrouter_guardrail_policy_scim_group_assignment.eng", "rate_limit"),
					func(_ *terraform.State) error {
						stub.mu.Lock()
						defer stub.mu.Unlock()
						if got := stub.assignments["sgm_stub_1"]["rate_limit"]; got != nil {
							return fmt.Errorf("want rate_limit cleared once the API applies the clear, got %v", got)
						}
						return nil
					},
				),
			},
		},
	})
}
