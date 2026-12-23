package acceptance

// Offline coverage for the four workspace-scoped guardrail policy resources
// (openrouter_guardrail_policy_budget, _moderation, _model_availability,
// _capacity).
//
// The live acceptance suite cannot exercise these routes yet: the policy
// backend is behind a flag on the test org, so every policy path answers 404
// there and a live test would prove nothing either way. This stub enforces the
// contract the provider has to satisfy and needs no credentials and no
// network, so it runs in the default offline gate.
//
// What it locks down, in the order the generated resources get it wrong:
//
//   - update sends the whole config, not just the fields that changed. The
//     route replaces the config wholesale, so a diff-shaped update silently
//     drops every field the caller left alone.
//   - an empty subject list reaches the wire as [], which is how assignments
//     are cleared. The SDK tags these fields `omitzero`, so an empty list that
//     serializes as nothing makes clearing inexpressible while Terraform
//     believes it succeeded.
//   - workspace_id travels as the documented query parameter on read and
//     delete. A workspace-scoped key needs no value to read its own policies
//     and an organization key cannot read without one, so a provider that
//     drops the parameter is untestable rather than wrong.
//   - a 404 on read removes the resource so the next plan re-creates it, and a
//     destroy reaches the API at all. The 404 answer to a delete of something
//     already gone stays code-read rather than tested: no test here drives a
//     destroy of a policy the stub has already dropped.
//   - import hydrates from the policy id alone when the key carries its own
//     workspace, and from <workspace_id>/<policy_id> when it does not. Read
//     needs a workspace scope, and no response model carries one back, so the
//     import identifier is the only channel that can supply it.
//   - clearing the budget limit reaches the wire as explicit nulls. The pair is
//     Optional+Computed, so removing it from configuration leaves the stored
//     value in the update body and the cap stays active while Terraform reads
//     as though it were removed.
//   - a config field or subject list that the configuration omits still reaches
//     the wire with its stored value. The update starts from state, so "an
//     omitted field is not sent" only holds for a field that is neither
//     configured nor stored, and both sibling descriptions said it generally.
//   - a write that moves a policy to another workspace is refused with 400, the
//     way the live route refuses it, and read and delete address the workspace
//     they name rather than any workspace. The generated resource planned an
//     in-place update for that change, which the route rejects, so the stub has
//     to reject it too for the replacement to be tested rather than assumed.
//   - removing the armor block clears Model Armor. It is the one object-valued
//     config field, so removal is the only clear gesture, and it needs the
//     attribute to be Optional without Computed: as Optional+Computed the stored
//     block is re-sent and the removal is a no-op Terraform cannot see.
//
// Run: go test ./internal/acceptance -run TestStubGuardrailPolicy -v

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
)

const (
	stubPolicyID    = "55555555-5555-5555-5555-555555555555"
	stubWorkspaceID = "66666666-6666-6666-6666-666666666666"
)

// guardrailPolicyStub answers like the Management API's policy routes: policies
// are stored per type, reads answer with the detail shape, and a read after a
// delete is a 404.
// retiredModerationConfigMessage is what the live route answers for the three
// moderation config fields it retired, measured on the account route 2026-11-20
// and on the workspace route 2026-11-23. The stub encodes it so a provider that
// sends one is caught here rather than in a customer's apply. Presence is the
// rule the stub applies; the live route's answer for a body that carries one of
// them with its default value was not probed.
const retiredModerationConfigMessage = "content_filter_patterns, content_filter_blocks_requests and pii_filters are legacy fields that inference does not enforce. Use content_filters or content_filter_builtins instead."

// retiredModerationConfigFields names the retired config fields a body carries.
func retiredModerationConfigFields(v any) []string {
	cfg, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	var found []string
	for _, k := range []string{"content_filter_patterns", "content_filter_blocks_requests", "pii_filters"} {
		if _, present := cfg[k]; present {
			found = append(found, k)
		}
	}
	return found
}

type guardrailPolicyStub struct {
	mu sync.Mutex
	// orgKey makes every read and delete require a workspace scope, the way the
	// real route behaves for an organization management key: the scope is
	// resolved from the workspace_id query parameter, and the fallback to the
	// key's own workspace exists only for a workspace-scoped key.
	orgKey bool
	// policies is keyed by type slug ("budget", "moderation", ...).
	policies map[string]map[string]any
	// createBodies and updateBodies are keyed the same way; last write wins,
	// which is what the assertions inspect.
	createBodies map[string]map[string]any
	updateBodies map[string]map[string]any
	// createScopes records the workspace_id of every create per type slug, in
	// order, which is how a replacement's two halves are told apart: the
	// destroy has to name the workspace the policy held and the create the one
	// the configuration asked for.
	createScopes  map[string][]string
	getQueries    []url.Values
	deleteQueries []url.Values
	deleted       map[string]bool
	// deleteCalls counts the DELETEs that reached the route, per type slug.
	// Destroys are asserted against it: a provider whose Delete returns early
	// still completes a destroy cleanly, so the request count is the only
	// signal that a destroy reached the API.
	deleteCalls map[string]int
	// retiredRejections counts writes the stub answered with the retired-field
	// message, which is how a test proves the provider never sent one.
	retiredRejections int
	// capacityForbidden answers every capacity route with the private-beta 403,
	// the way the live API answers an organization without the entitlement.
	capacityForbidden bool
}

// capacityNotEnabledMessage is what the live capacity routes answer, with 403,
// for an organization without the private-beta entitlement
// (cfw-public-api's capacityNotEnabled).
const capacityNotEnabledMessage = "Capacity policies are only available to Enterprise customers in the private beta."

func newGuardrailPolicyStub(t *testing.T) (*httptest.Server, *guardrailPolicyStub) {
	t.Helper()
	s := &guardrailPolicyStub{
		policies:     map[string]map[string]any{},
		createBodies: map[string]map[string]any{},
		updateBodies: map[string]map[string]any{},
		createScopes: map[string][]string{},
		deleted:      map[string]bool{},
		deleteCalls:  map[string]int{},
	}
	writeJSON := func(w http.ResponseWriter, code int, body any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(body)
	}
	notFound := func(w http.ResponseWriter, message string) {
		writeJSON(w, http.StatusNotFound, map[string]any{
			"error": map[string]any{"code": 404, "message": message},
		})
	}
	// The live route answers every malformed policy request with the same
	// shape, including a write that carries a query string.
	badRequest := func(w http.ResponseWriter, message string) {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error": map[string]any{"code": 400, "message": message},
		})
	}

	// The detail shape is what read hydrates from, and it is the only shape
	// carrying the subject lists, so the stub always answers every required
	// field rather than relying on the provider tolerating omissions.
	detail := func(p map[string]any) map[string]any {
		list := func(key string) []any {
			if v, ok := p[key].([]any); ok {
				return v
			}
			return []any{}
		}
		isDefault, ok := p["is_workspace_default"].(bool)
		if !ok {
			isDefault = false
		}
		return map[string]any{
			"id":                        p["id"],
			"name":                      p["name"],
			"policy_type":               p["policy_type"],
			"config":                    p["config"],
			"is_workspace_default":      isDefault,
			"member_ids":                list("member_ids"),
			"api_key_hashes":            list("api_key_hashes"),
			"opted_out_member_ids":      list("opted_out_member_ids"),
			"opted_out_api_key_hashes":  list("opted_out_api_key_hashes"),
			"overridden_member_ids":     []any{},
			"overridden_api_key_hashes": []any{},
			"updated_at":                "2026-11-11T00:00:00Z",
		}
	}
	// The short shape is what create and update answer with.
	short := func(p map[string]any) map[string]any {
		return map[string]any{
			"id":          p["id"],
			"name":        p["name"],
			"policy_type": p["policy_type"],
			"config":      p["config"],
		}
	}

	mux := http.NewServeMux()
	for _, slug := range []string{"budget", "moderation", "model-availability", "capacity"} {
		mux.HandleFunc("POST /guardrails/policies/"+slug, func(w http.ResponseWriter, r *http.Request) {
			// A write carries no query string on this route: the scope lives in
			// the body for create and update, and the live API rejects a write
			// that adds one. Nothing else here would notice a stray parameter.
			if r.URL.RawQuery != "" {
				badRequest(w, "Invalid guardrail policy request")
				return
			}
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"code": 400, "message": "bad json"}})
				return
			}
			if retired := retiredModerationConfigFields(body["config"]); len(retired) > 0 {
				s.mu.Lock()
				s.retiredRejections++
				s.mu.Unlock()
				badRequest(w, retiredModerationConfigMessage)
				return
			}
			body["id"] = stubPolicyID
			s.mu.Lock()
			s.createBodies[slug] = body
			if ws, _ := body["workspace_id"].(string); ws != "" {
				s.createScopes[slug] = append(s.createScopes[slug], ws)
			}
			s.policies[slug] = body
			// A create puts a policy of this type back, so the read that follows
			// one has to succeed even when an earlier delete in the same test
			// marked the type gone. Without this, a replacement (destroy then
			// create) could never read the policy it just created.
			s.deleted[slug] = false
			s.mu.Unlock()
			writeJSON(w, http.StatusCreated, map[string]any{"data": short(body)})
		})

		mux.HandleFunc("GET /guardrails/policies/"+slug+"/{id}", func(w http.ResponseWriter, r *http.Request) {
			s.mu.Lock()
			s.getQueries = append(s.getQueries, r.URL.Query())
			p, ok := s.policies[slug]
			gone := s.deleted[slug]
			s.mu.Unlock()
			if s.orgKey && r.URL.Query().Get("workspace_id") == "" {
				badRequest(w, "Invalid guardrail policy request")
				return
			}
			// The scope addresses the policy, so one naming another workspace
			// is a read of something this key cannot see, which the route
			// answers with 404. Without this, a provider that scoped its read
			// to the wrong workspace would still hydrate state from here.
			if storedWS, _ := p["workspace_id"].(string); storedWS != "" {
				if ws := r.URL.Query().Get("workspace_id"); ws != "" && ws != storedWS {
					notFound(w, "Policy not found.")
					return
				}
			}
			// The route addresses one policy: an id the stub does not hold is a
			// 404 rather than a read of whatever it does hold. Without this, a
			// request carrying the wrong id still hydrates state.
			if stored, _ := p["id"].(string); stored != "" && r.PathValue("id") != stored {
				notFound(w, "Policy not found.")
				return
			}
			if !ok || gone {
				notFound(w, "Policy not found.")
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"data": detail(p)})
		})

		mux.HandleFunc("PUT /guardrails/policies/"+slug+"/{id}", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.RawQuery != "" {
				badRequest(w, "Invalid guardrail policy request")
				return
			}
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"code": 400, "message": "bad json"}})
				return
			}
			s.mu.Lock()
			stored := s.policies[slug]
			s.mu.Unlock()
			if stored != nil {
				if id, _ := stored["id"].(string); id != "" && r.PathValue("id") != id {
					notFound(w, "Policy not found.")
					return
				}
			}
			// The route refuses a write that moves a policy to another
			// workspace, which is the contract the resource's plan modifier
			// exists for. Without this the stub accepts what the live API
			// answers with 400 "Policy belongs to a different workspace", so a
			// provider that planned an in-place update would pass here.
			if stored != nil {
				if storedWS, _ := stored["workspace_id"].(string); storedWS != "" {
					if ws, _ := body["workspace_id"].(string); ws != "" && ws != storedWS {
						badRequest(w, "Policy belongs to a different workspace")
						return
					}
				}
			}
			// An organization key names the workspace it is writing to on every
			// write, create and update alike.
			if s.orgKey {
				if ws, _ := body["workspace_id"].(string); ws == "" {
					badRequest(w, "Invalid guardrail policy request")
					return
				}
			}
			if retired := retiredModerationConfigFields(body["config"]); len(retired) > 0 {
				s.mu.Lock()
				s.retiredRejections++
				s.mu.Unlock()
				badRequest(w, retiredModerationConfigMessage)
				return
			}
			// The route takes the subject lists both or neither: a body naming
			// none keeps the stored assignments, a body naming both replaces
			// them, and a body naming one is the same 400 as any other malformed
			// request (confirmed live 2026-12-01).
			_, namesMembers := body["member_ids"]
			_, namesKeys := body["api_key_hashes"]
			if namesMembers != namesKeys {
				badRequest(w, "Invalid guardrail policy request")
				return
			}
			s.mu.Lock()
			s.updateBodies[slug] = body
			// The route replaces what it is given, so the stored policy is the
			// body plus whatever the body did not name.
			p := s.policies[slug]
			for k, v := range body {
				p[k] = v
			}
			s.mu.Unlock()
			writeJSON(w, http.StatusOK, map[string]any{"data": short(p)})
		})

		mux.HandleFunc("DELETE /guardrails/policies/"+slug+"/{id}", func(w http.ResponseWriter, r *http.Request) {
			s.mu.Lock()
			s.deleteQueries = append(s.deleteQueries, r.URL.Query())
			s.deleteCalls[slug]++
			p, ok := s.policies[slug]
			already := s.deleted[slug]
			s.deleted[slug] = true
			s.mu.Unlock()
			if s.orgKey && r.URL.Query().Get("workspace_id") == "" {
				badRequest(w, "Invalid guardrail policy request")
				return
			}
			// The destroy half of a replacement has to address the workspace
			// the policy is in, not the one it is moving to.
			if storedWS, _ := p["workspace_id"].(string); storedWS != "" {
				if ws := r.URL.Query().Get("workspace_id"); ws != "" && ws != storedWS {
					notFound(w, "Policy not found.")
					return
				}
			}
			if stored, _ := p["id"].(string); stored != "" && r.PathValue("id") != stored {
				notFound(w, "Policy not found.")
				return
			}
			if !ok || already {
				// The generated resource accepts 200 or 404 here, which is what
				// makes a destroy of something already gone a no-op.
				notFound(w, "Policy not found.")
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"data": true})
		})
	}

	// The entitlement gate runs before the body is read, so it answers every
	// capacity route the same way whatever the request carries.
	gated := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		forbidden := s.capacityForbidden
		s.mu.Unlock()
		if forbidden && strings.HasPrefix(r.URL.Path, "/guardrails/policies/capacity") {
			writeJSON(w, http.StatusForbidden, map[string]any{
				"error": map[string]any{"code": 403, "message": capacityNotEnabledMessage},
			})
			return
		}
		mux.ServeHTTP(w, r)
	})

	srv := httptest.NewServer(gated)
	t.Cleanup(srv.Close)
	return srv, s
}

// newOrgKeyGuardrailPolicyStub answers like the API does for an organization
// management key: every read and delete needs an explicit workspace scope.
func newOrgKeyGuardrailPolicyStub(t *testing.T) (*httptest.Server, *guardrailPolicyStub) {
	t.Helper()
	srv, s := newGuardrailPolicyStub(t)
	s.orgKey = true
	return srv, s
}

// seedRetiredModerationConfig gives the stored moderation policy the three
// retired config fields, the way a policy created before the retirement reads
// back. A test then proves the provider neither hydrates them into state nor
// sends them on an update.
func (s *guardrailPolicyStub) seedRetiredModerationConfig() {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.policies["moderation"]
	if p == nil {
		return
	}
	cfg, _ := p["config"].(map[string]any)
	if cfg == nil {
		cfg = map[string]any{}
	}
	cfg["content_filter_blocks_requests"] = false
	cfg["content_filter_patterns"] = []any{"legacy-pattern"}
	cfg["pii_filters"] = []any{map[string]any{"action": "flag", "entity_type": "email"}}
	p["config"] = cfg
}

// storedSubjects reports the subject lists the stub currently holds for a
// policy, so a test can prove the route kept them rather than inferring it from
// the provider's state.
func (s *guardrailPolicyStub) storedSubjects(t *testing.T, slug string) map[string][]any {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.policies[slug]
	if !ok {
		t.Fatalf("no stored %s policy", slug)
	}
	got := map[string][]any{}
	for _, key := range []string{"member_ids", "api_key_hashes"} {
		list, _ := p[key].([]any)
		got[key] = list
	}
	return got
}

func (s *guardrailPolicyStub) lastUpdate(t *testing.T, slug string) map[string]any {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	body, ok := s.updateBodies[slug]
	if !ok {
		t.Fatalf("no update reached the stub for %s", slug)
	}
	return body
}

func (s *guardrailPolicyStub) lastCreate(t *testing.T, slug string) map[string]any {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	body, ok := s.createBodies[slug]
	if !ok {
		t.Fatalf("no create reached the stub for %s", slug)
	}
	return body
}

// createdScopes reports the workspace_id of every create that reached the route
// for a type slug, in order.
func (s *guardrailPolicyStub) createdScopes(slug string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.createScopes[slug]...)
}

// deleteScopes reports the workspace_id every delete carried, skipping the ones
// that carried none.
func (s *guardrailPolicyStub) deleteScopes() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	scopes := []string{}
	for _, q := range s.deleteQueries {
		if ws := q.Get("workspace_id"); ws != "" {
			scopes = append(scopes, ws)
		}
	}
	return scopes
}

// deleteCount reports how many DELETEs reached the route for a type slug.
func (s *guardrailPolicyStub) deleteCount(slug string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.deleteCalls[slug]
}

// stubProviderBlock renders a provider block pointed at the stub server.
func stubProviderBlock(serverURL string) string {
	return fmt.Sprintf(`
provider "openrouter" {
  api_key    = "sk-stub-not-a-real-key"
  server_url = %q
}
`, serverURL)
}

// stubPolicyResource renders one policy resource of the named type. attrs
// carries the type-specific body, and must set name.
func stubPolicyResource(slug, policyType, attrs string) string {
	return fmt.Sprintf(`
resource "openrouter_guardrail_policy_%s" "test" {
  policy_type = %q
%s}
`, slug, policyType, attrs)
}

// guardrailPolicyStubConfig renders a provider block and one policy resource.
func guardrailPolicyStubConfig(serverURL, slug, policyType, attrs string) string {
	return stubProviderBlock(serverURL) + stubPolicyResource(slug, policyType, attrs)
}

// TestStubGuardrailPolicyBudgetUpdateSendsWholeConfig is the regression test
// for the whole-config replacement rule: a step that changes only the name must
// still send every configured config field.
func TestStubGuardrailPolicyBudgetUpdateSendsWholeConfig(t *testing.T) {
	t.Setenv("TF_ACC", "1")

	srv, stub := newGuardrailPolicyStub(t)

	config := func(name string) string {
		return guardrailPolicyStubConfig(srv.URL, "budget", "budget", fmt.Sprintf(`
  config = {
    include_byok_in_budgets = true
    limit_usd               = 50
    reset_interval          = "monthly"
  }
  name = %q
`, name))
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: config("stub budget"),
				Check:  resource.TestCheckResourceAttrSet("openrouter_guardrail_policy_budget.test", "id"),
			},
			{
				Config: config("renamed budget"),
				Check:  resource.TestCheckResourceAttr("openrouter_guardrail_policy_budget.test", "name", "renamed budget"),
			},
		},
	})

	body := stub.lastUpdate(t, "budget")
	if got := body["name"]; got != "renamed budget" {
		t.Errorf("update sent name=%v, want %q", got, "renamed budget")
	}
	// policy_type is create-only: the update request schema has no such field,
	// so sending it would be a contract violation rather than a requirement.
	if got, present := body["policy_type"]; present {
		t.Errorf("update sent policy_type=%v; the type is fixed at create and the route does not accept it", got)
	}
	if got := stub.lastCreate(t, "budget")["policy_type"]; got != "budget" {
		t.Errorf("create sent policy_type=%v, want %q", got, "budget")
	}
	cfg, ok := body["config"].(map[string]any)
	if !ok {
		t.Fatalf("update sent config as %T, want an object", body["config"])
	}
	want := map[string]any{
		"include_byok_in_budgets": true,
		"limit_usd":               float64(50),
		"reset_interval":          "monthly",
	}
	for k, v := range want {
		got, present := cfg[k]
		if !present {
			t.Errorf("update dropped config.%s; the route replaces the whole config, so an absent field is lost", k)
			continue
		}
		if !reflect.DeepEqual(got, v) {
			t.Errorf("update sent config.%s=%v (%T), want %v (%T)", k, got, got, v, v)
		}
	}
}

// TestStubGuardrailPolicyBudgetEmptySubjectListsArriveAsEmptyArrays covers the
// clearing path. Removing every member from a policy is expressed by sending an
// empty list; if the SDK's omitzero tag swallowed it, Terraform would record an
// empty list while the API kept the old assignments.
func TestStubGuardrailPolicyBudgetEmptySubjectListsArriveAsEmptyArrays(t *testing.T) {
	t.Setenv("TF_ACC", "1")

	srv, stub := newGuardrailPolicyStub(t)

	config := func(name string) string {
		return guardrailPolicyStubConfig(srv.URL, "budget", "budget", fmt.Sprintf(`
  config = {
    include_byok_in_budgets = false
  }
  api_key_hashes = []
  member_ids     = []
  name           = %q
`, name))
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: config("stub budget")},
			{
				Config: config("renamed budget"),
				Check:  resource.TestCheckResourceAttr("openrouter_guardrail_policy_budget.test", "member_ids.#", "0"),
			},
		},
	})

	for _, tc := range []struct {
		what string
		body map[string]any
	}{
		{"create", stub.lastCreate(t, "budget")},
		{"update", stub.lastUpdate(t, "budget")},
	} {
		for _, key := range []string{"member_ids", "api_key_hashes"} {
			got, present := tc.body[key]
			if !present {
				t.Errorf("%s omitted %s; an empty list has to reach the wire as [] to clear assignments", tc.what, key)
				continue
			}
			list, ok := got.([]any)
			if !ok {
				t.Errorf("%s sent %s as %T, want an array", tc.what, key, got)
				continue
			}
			if len(list) != 0 {
				t.Errorf("%s sent %s with %d entries, want 0: %v", tc.what, key, len(list), list)
			}
		}
	}
}

// TestStubGuardrailPolicyWorkspaceIDSentAsQueryParameter proves the selector
// travels where the API documents it: as a query parameter on read and delete,
// not in the path or the body.
func TestStubGuardrailPolicyWorkspaceIDSentAsQueryParameter(t *testing.T) {
	t.Setenv("TF_ACC", "1")

	srv, stub := newGuardrailPolicyStub(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: guardrailPolicyStubConfig(srv.URL, "budget", "budget", fmt.Sprintf(`
  config = {
    include_byok_in_budgets = true
  }
  name         = "stub policy"
  workspace_id = %q
`, stubWorkspaceID)),
				Check: resource.TestCheckResourceAttr("openrouter_guardrail_policy_budget.test", "workspace_id", stubWorkspaceID),
			},
		},
	})

	stub.mu.Lock()
	defer stub.mu.Unlock()
	if len(stub.getQueries) == 0 {
		t.Fatal("read never reached the stub")
	}
	for i, q := range stub.getQueries {
		if got := q.Get("workspace_id"); got != stubWorkspaceID {
			t.Errorf("read call %d sent workspace_id=%q, want %q", i, got, stubWorkspaceID)
		}
	}
	if len(stub.deleteQueries) == 0 {
		t.Fatal("destroy never issued a DELETE")
	}
	for i, q := range stub.deleteQueries {
		if got := q.Get("workspace_id"); got != stubWorkspaceID {
			t.Errorf("delete call %d sent workspace_id=%q, want %q", i, got, stubWorkspaceID)
		}
	}
}

// TestStubGuardrailPolicyVanishedLeavesState covers a policy deleted out from
// under Terraform: read must drop it from state so the next plan re-creates it,
// with no error, and the destroy that follows must accept a 404.
func TestStubGuardrailPolicyVanishedLeavesState(t *testing.T) {
	t.Setenv("TF_ACC", "1")

	srv, stub := newGuardrailPolicyStub(t)
	cfg := guardrailPolicyStubConfig(srv.URL, "budget", "budget", `
  config = {
    include_byok_in_budgets = true
  }
  name = "stub policy"
`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: cfg},
			{
				PreConfig: func() {
					stub.mu.Lock()
					stub.deleted["budget"] = true
					stub.mu.Unlock()
				},
				// No Config here on purpose: RefreshState works against the
				// config from the previous step, and a step cannot carry both.
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				// ExpectNonEmptyPlan on its own permits a plan of any shape, so
				// it can never fail. The plan check is what asserts that the
				// refresh dropped the resource and the next plan re-creates it.
				RefreshPlanChecks: resource.RefreshPlanChecks{
					PostRefresh: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("openrouter_guardrail_policy_budget.test", plancheck.ResourceActionCreate),
					},
				},
			},
		},
	})
}

// TestStubGuardrailPolicyImportByPolicyID covers import: the policy id alone
// has to hydrate state. workspace_id is ignored because no response model
// carries it, so import cannot recover it.
func TestStubGuardrailPolicyImportByPolicyID(t *testing.T) {
	t.Setenv("TF_ACC", "1")

	srv, _ := newGuardrailPolicyStub(t)
	cfg := guardrailPolicyStubConfig(srv.URL, "budget", "budget", fmt.Sprintf(`
  config = {
    include_byok_in_budgets = true
  }
  name         = "stub policy"
  workspace_id = %q
`, stubWorkspaceID))

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: cfg},
			{
				ResourceName:            "openrouter_guardrail_policy_budget.test",
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"workspace_id"},
			},
		},
	})
}

// TestStubGuardrailPolicyOtherFamiliesLifecycle is the smoke test for the two
// families that share the generated lifecycle code with budget: they have to
// create, read and destroy against their own routes.
func TestStubGuardrailPolicyOtherFamiliesLifecycle(t *testing.T) {
	t.Setenv("TF_ACC", "1")

	srv, stub := newGuardrailPolicyStub(t)

	config := stubProviderBlock(srv.URL) +
		stubPolicyResource("moderation", "moderation", `
  config = {}
  name   = "stub moderation policy"
`) +
		stubPolicyResource("model_availability", "model_availability", `
  config = {}
  name   = "stub model availability policy"
`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("openrouter_guardrail_policy_moderation.test", "id"),
					resource.TestCheckResourceAttrSet("openrouter_guardrail_policy_model_availability.test", "id"),
					resource.TestCheckResourceAttr("openrouter_guardrail_policy_moderation.test", "policy_type", "moderation"),
					resource.TestCheckResourceAttr("openrouter_guardrail_policy_model_availability.test", "policy_type", "model_availability"),
				),
			},
		},
	})

	// Destroy runs as resource.Test finishes, so the DELETEs it issued are
	// assertable here. Without this the test passes when Delete never reaches
	// the API at all, which is how it read before.
	for _, slug := range []string{"moderation", "model-availability"} {
		if got := stub.deleteCount(slug); got == 0 {
			t.Errorf("%s: destroy sent no DELETE to the stub, so the policy was never destroyed", slug)
		}
	}

	for _, tc := range []struct{ slug, policyType string }{
		{"moderation", "moderation"},
		// The route slug is hyphenated and the type value is underscored, which
		// is a trap for anyone writing this config by hand.
		{"model-availability", "model_availability"},
	} {
		if got := stub.lastCreate(t, tc.slug)["policy_type"]; got != tc.policyType {
			t.Errorf("%s create sent policy_type=%v, want %q", tc.slug, got, tc.policyType)
		}
	}
}

// orgKeyPolicyConfig is the config the import tests start from: a policy that
// declares its workspace, as an organization key has to.
func orgKeyPolicyConfig(serverURL string) string {
	return guardrailPolicyStubConfig(serverURL, "budget", "budget", fmt.Sprintf(`
  config = {
    include_byok_in_budgets = true
  }
  name         = "stub policy"
  workspace_id = %q
`, stubWorkspaceID))
}

// TestStubGuardrailPolicyImportRejectsAMissingWorkspaceScope locks the failure
// the import has to avoid: with an organization management key and an import id
// that carries no scope, the read the import issues is a 400. Importing by id
// alone only works for a workspace-scoped key, so this is the guard that the
// provider resolves the scope rather than writing state it cannot read back.
func TestStubGuardrailPolicyImportRejectsAMissingWorkspaceScope(t *testing.T) {
	t.Setenv("TF_ACC", "1")

	srv, _ := newOrgKeyGuardrailPolicyStub(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: orgKeyPolicyConfig(srv.URL)},
			{
				ResourceName:  "openrouter_guardrail_policy_budget.test",
				ImportState:   true,
				ImportStateId: stubPolicyID,
				ExpectError:   regexp.MustCompile(`400`),
			},
		},
	})
}

// TestStubGuardrailPolicyImportByQualifiedID covers the fix: the import id can
// carry the scope, and a read issued during and after the import sends it.
// workspace_id is part of the verified state, so an import that dropped it would
// fail the comparison against the config-managed state.
func TestStubGuardrailPolicyImportByQualifiedID(t *testing.T) {
	t.Setenv("TF_ACC", "1")

	srv, stub := newOrgKeyGuardrailPolicyStub(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: orgKeyPolicyConfig(srv.URL)},
			{
				ResourceName:      "openrouter_guardrail_policy_budget.test",
				ImportState:       true,
				ImportStateId:     stubWorkspaceID + "/" + stubPolicyID,
				ImportStateVerify: true,
			},
		},
	})

	stub.mu.Lock()
	defer stub.mu.Unlock()
	if len(stub.getQueries) == 0 {
		t.Fatal("read never reached the stub")
	}
	for i, q := range stub.getQueries {
		if got := q.Get("workspace_id"); got != stubWorkspaceID {
			t.Errorf("read call %d sent workspace_id=%q, want %q", i, got, stubWorkspaceID)
		}
	}
}

// TestStubGuardrailPolicyBudgetClearingTheLimitSendsNulls is the regression test
// for the clearing path. The route needs limit_usd and reset_interval present on
// every update, with null meaning unset, so a configuration that drops the pair
// has to put nulls on the wire. While the attributes stay Computed, removing them
// leaves them unknown in the plan, the merge keeps the stored values, and the
// update re-sends the old cap: Terraform reads as though the limit were gone
// while the API keeps enforcing it.
func TestStubGuardrailPolicyBudgetClearingTheLimitSendsNulls(t *testing.T) {
	t.Setenv("TF_ACC", "1")

	srv, stub := newGuardrailPolicyStub(t)

	config := func(configBody string) string {
		return guardrailPolicyStubConfig(srv.URL, "budget", "budget", configBody+`  name = "stub budget"
`)
	}
	const (
		withLimit = `  config = {
    include_byok_in_budgets = true
    limit_usd               = 50
    reset_interval          = "monthly"
  }
`
		withoutLimit = `  config = {
    include_byok_in_budgets = true
  }
`
	)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: config(withLimit),
				Check:  resource.TestCheckResourceAttr("openrouter_guardrail_policy_budget.test", "config.limit_usd", "50"),
			},
			{
				Config: config(withoutLimit),
				Check:  resource.TestCheckNoResourceAttr("openrouter_guardrail_policy_budget.test", "config.limit_usd"),
			},
		},
	})

	body := stub.lastUpdate(t, "budget")
	cfg, ok := body["config"].(map[string]any)
	if !ok {
		t.Fatalf("update sent config as %T, want an object", body["config"])
	}
	for _, key := range []string{"limit_usd", "reset_interval"} {
		got, present := cfg[key]
		if !present {
			t.Errorf("update omitted config.%s; the route replaces the whole config, so the field has to be present and null to clear the cap", key)
			continue
		}
		if got != nil {
			t.Errorf("update sent config.%s=%v, want null: an omitted limit is cleared by sending explicit nulls", key, got)
		}
	}
}

// TestStubGuardrailPolicyModerationNameOnlyUpdateKeepsStoredConfig pins the
// behaviour the moderation description used to state wrongly. The update starts
// from state, so a config field the policy already holds is re-sent even when
// the configuration names none of it: "an omitted field is not sent" is only
// true for a field that is neither configured nor stored.
// TestStubGuardrailPolicyModerationOmittedConfigValueComesFromState is the
// regression test for the sentence the moderation description used to carry:
// "an omitted field is not sent". The update starts from state, so a config
// field the policy already holds is re-sent when the configuration omits it,
// and the omission is only a true absence for a field that is neither
// configured nor stored. Armor stays configured on purpose: with the attribute
// now Optional instead of Optional+Computed, removing that block is a clear
// rather than an omission, and it is covered by its own test.
func TestStubGuardrailPolicyModerationOmittedConfigValueComesFromState(t *testing.T) {
	t.Setenv("TF_ACC", "1")

	srv, stub := newGuardrailPolicyStub(t)

	config := func(name string, blocksRequests bool) string {
		scalar := ""
		if blocksRequests {
			scalar = "\n    broadcast_model_armor_flagged_requests = true"
		}
		return guardrailPolicyStubConfig(srv.URL, "moderation", "moderation", fmt.Sprintf(`
  config = {
    armor = {
      mode     = "audit"
      on_error = "log"
    }%s
  }
  name = %q
`, scalar, name))
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: config("stub moderation policy", true)},
			// Step two omits the scalar: nothing in the configuration names it.
			{Config: config("stub moderation policy renamed", false)},
		},
	})

	body := stub.lastUpdate(t, "moderation")
	cfg, ok := body["config"].(map[string]any)
	if !ok {
		t.Fatalf("update sent config as %T, want an object", body["config"])
	}
	if got := cfg["broadcast_model_armor_flagged_requests"]; got != true {
		t.Errorf("update sent broadcast_model_armor_flagged_requests=%v after the configuration omitted it, want the stored true: the update starts from state", got)
	}
	armor, ok := cfg["armor"].(map[string]any)
	if !ok {
		t.Fatalf("update dropped config.armor, which was still configured: got %T", cfg["armor"])
	}
	if got := armor["mode"]; got != "audit" {
		t.Errorf("update sent config.armor.mode=%v, want %q", got, "audit")
	}
}

func TestStubGuardrailPolicyModerationRemovingArmorClearsIt(t *testing.T) {
	t.Setenv("TF_ACC", "1")

	srv, stub := newGuardrailPolicyStub(t)

	config := func(armor bool) string {
		body := ""
		if armor {
			body = `
    armor = {
      mode     = "audit"
      on_error = "log"
    }`
		}
		return guardrailPolicyStubConfig(srv.URL, "moderation", "moderation", fmt.Sprintf(`
  config = {%s
    broadcast_model_armor_flagged_requests = true
  }
  name = "stub moderation policy"
`, body))
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: config(true),
				Check:  resource.TestCheckResourceAttr("openrouter_guardrail_policy_moderation.test", "config.armor.mode", "audit"),
			},
			{
				Config: config(false),
				Check:  resource.TestCheckResourceAttr("openrouter_guardrail_policy_moderation.test", "config.armor.%", "0"),
			},
		},
	})

	body := stub.lastUpdate(t, "moderation")
	cfg, ok := body["config"].(map[string]any)
	if !ok {
		t.Fatalf("update sent config as %T, want an object", body["config"])
	}
	if got, present := cfg["armor"]; present {
		t.Errorf("update sent config.armor=%v after the block was removed; the route replaces the config wholesale, so the key has to be absent for the stored configuration to be cleared", got)
	}
}

// stubPolicyFamilies lists the three workspace policy resources with their
// route slugs, so a rule that belongs to the route runs over the whole family
// rather than one member of it.
func stubPolicyFamilies() []struct {
	resource   string
	policyType string
	route      string
	config     string
} {
	return []struct {
		resource   string
		policyType string
		route      string
		config     string
	}{
		{"budget", "budget", "budget", `
  config = {
    include_byok_in_budgets = true
    limit_usd               = 50
    reset_interval          = "monthly"
  }`},
		{"moderation", "moderation", "moderation", `
  config = {}`},
		{"model_availability", "model_availability", "model-availability", `
  config = {}`},
	}
}

// TestStubGuardrailPolicyOmittedSubjectListsAreNotResent covers the three
// workspace policy resources together, because the rule is the route's and not
// one resource's: a step that names neither `member_ids` nor `api_key_hashes`
// has to send neither of them.
//
// The route keeps the stored assignments for a body that omits both lists and
// refuses a body that names only one with 400 `Invalid guardrail policy
// request`; both were confirmed against the live API on 2026-12-01. So the
// failing shape is the one the generated request builder produces on its own:
// merge fills an Optional+Computed list from state before the write, the update
// carries that stored list, and a subject whose assignment was destroyed earlier
// in the same apply is assigned again.
func TestStubGuardrailPolicyOmittedSubjectListsAreNotResent(t *testing.T) {
	t.Setenv("TF_ACC", "1")

	const (
		memberID = "user_2abcDEFghiJKLmnoPQRstu"
		keyHash  = "c56454edb818d6b14bc0d61c46025f1450b0f4012d12304ab40aacb519fcbc93"
	)

	for _, tc := range stubPolicyFamilies() {
		t.Run(tc.resource, func(t *testing.T) {
			srv, stub := newGuardrailPolicyStub(t)

			config := func(name string, withAssignments bool) string {
				assignments := ""
				if withAssignments {
					assignments = fmt.Sprintf(`
  api_key_hashes = [%q]
  member_ids     = [%q]`, keyHash, memberID)
				}
				return guardrailPolicyStubConfig(srv.URL, tc.resource, tc.policyType, fmt.Sprintf(`%s%s
  name = %q
`, tc.config, assignments, name))
			}

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: protoV6ProviderFactories(),
				Steps: []resource.TestStep{
					{Config: config("stub policy with assignments", true)},
					// Step two names neither list. The route keeps what it holds,
					// so the update has to carry neither key: sending the stored
					// copy is what re-assigns a subject an assignment destroy
					// removed earlier in the same apply.
					{Config: config("stub policy renamed", false)},
				},
			})

			body := stub.lastUpdate(t, tc.route)
			for _, key := range []string{"member_ids", "api_key_hashes"} {
				if got, present := body[key]; present {
					t.Errorf("update sent %s=%v for a configuration that named neither list, want the key absent: the route keeps the stored assignments on omission, and a list sent here re-assigns subjects whose assignment was just destroyed", key, got)
				}
			}
			if got := stub.storedSubjects(t, tc.route); len(got["member_ids"]) != 1 || len(got["api_key_hashes"]) != 1 {
				t.Errorf("policy lost its assignments after an update that named neither list: %v", got)
			}
		})
	}
}

// TestStubGuardrailPolicyConfiguredSubjectListsStillTravel is the other half,
// over the same family: naming both lists has to keep sending both, because the
// route replaces the stored assignments with what it is handed.
func TestStubGuardrailPolicyConfiguredSubjectListsStillTravel(t *testing.T) {
	t.Setenv("TF_ACC", "1")

	const (
		memberID = "user_2abcDEFghiJKLmnoPQRstu"
		keyHash  = "c56454edb818d6b14bc0d61c46025f1450b0f4012d12304ab40aacb519fcbc93"
	)

	for _, tc := range stubPolicyFamilies() {
		t.Run(tc.resource, func(t *testing.T) {
			srv, stub := newGuardrailPolicyStub(t)

			config := func(name string) string {
				return guardrailPolicyStubConfig(srv.URL, tc.resource, tc.policyType, fmt.Sprintf(`%s
  api_key_hashes = [%q]
  member_ids     = [%q]
  name = %q
`, tc.config, keyHash, memberID, name))
			}

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: protoV6ProviderFactories(),
				Steps: []resource.TestStep{
					{Config: config("stub policy with assignments")},
					{Config: config("stub policy renamed")},
				},
			})

			body := stub.lastUpdate(t, tc.route)
			for key, want := range map[string]string{"member_ids": memberID, "api_key_hashes": keyHash} {
				got, ok := body[key].([]any)
				if !ok {
					t.Fatalf("update sent %s as %T, want the configured list", key, body[key])
				}
				if len(got) != 1 || got[0] != want {
					t.Errorf("update sent %s=%v, want exactly [%q]", key, got, want)
				}
			}
		})
	}
}

// TestStubGuardrailPolicyModelAvailabilityOmittedConfigComesFromState pins the
// same rule for the sibling family, whose description carried the same wrong
// sentence about omitted lists. Its config fields are Optional+Computed as well,
// so a step whose config names none of them re-sends what the policy holds.
func TestStubGuardrailPolicyModelAvailabilityOmittedConfigComesFromState(t *testing.T) {
	t.Setenv("TF_ACC", "1")

	srv, stub := newGuardrailPolicyStub(t)

	const allowedModel = "openai/gpt-4o"

	config := func(name string, configured bool) string {
		body := ""
		if configured {
			body = fmt.Sprintf(`
  config = {
    allowed_models = [%q]
    enforce_zdr    = true
  }
`, allowedModel)
		} else {
			body = `
  config = {}
`
		}
		return guardrailPolicyStubConfig(srv.URL, "model_availability", "model_availability", fmt.Sprintf(`%s  name = %q
`, body, name))
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: config("stub model availability policy", true)},
			// An empty config names nothing: every field has to come from state.
			{Config: config("stub model availability policy renamed", false)},
		},
	})

	body := stub.lastUpdate(t, "model-availability")
	cfg, ok := body["config"].(map[string]any)
	if !ok {
		t.Fatalf("update sent config as %T, want an object", body["config"])
	}
	if got := cfg["enforce_zdr"]; got != true {
		t.Errorf("update sent enforce_zdr=%v for a config that omitted it, want the stored true", got)
	}
	got, ok := cfg["allowed_models"].([]any)
	if !ok {
		t.Fatalf("update sent allowed_models as %T, want the stored list", cfg["allowed_models"])
	}
	if len(got) != 1 || got[0] != allowedModel {
		t.Errorf("update sent allowed_models=%v for a config that omitted it, want exactly [%q]", got, allowedModel)
	}
}

// TestStubGuardrailPolicyWorkspaceChangeForcesReplacement locks the plan-time
// contract for workspace_id on every family that carries the attribute. The
// route answers an update that carries a different workspace_id with 400
// "Policy belongs to a different workspace", so a change has to plan a
// replacement rather than the in-place update the generated resource planned on
// its own. A step whose configuration did not change has to plan nothing, so
// the replacement fires on a real change rather than on every plan. A plan that
// removes the attribute has to fail, because the update omits it, the route
// keeps the policy where it is, and state would record a workspace the API
// never applied while the read that follows needs that workspace as its scope.
//
// Every case runs against a stub in organization-key mode, where a request that
// drops its workspace scope is an error rather than an implicit one, and each
// one asserts both halves of the replacement: the policy is created in the new
// workspace and deleted in the one it held.
func TestStubGuardrailPolicyWorkspaceChangeForcesReplacement(t *testing.T) {
	t.Setenv("TF_ACC", "1")

	for _, tc := range []struct {
		name       string
		slug       string
		pathSlug   string
		policyType string
		attrs      string
	}{
		{
			name:       "budget",
			slug:       "budget",
			pathSlug:   "budget",
			policyType: "budget",
			attrs:      "  config = {\n    include_byok_in_budgets = true\n  }\n",
		},
		{
			name:       "moderation",
			slug:       "moderation",
			pathSlug:   "moderation",
			policyType: "moderation",
			attrs:      "  config = {}\n",
		},
		{
			name:       "model_availability",
			slug:       "model_availability",
			pathSlug:   "model-availability",
			policyType: "model_availability",
			attrs:      "  config = {}\n",
		},
		{
			name:       "capacity",
			slug:       "capacity",
			pathSlug:   "capacity",
			policyType: "rate_limit",
			attrs:      capacityPolicyAttrs,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, stub := newGuardrailPolicyStub(t)
			stub.orgKey = true

			addr := "openrouter_guardrail_policy_" + tc.slug + ".test"
			// The route validates workspace_id as a UUID on every operation, so the
			// fixture carries UUIDs: a slug would exercise a shape the API refuses.
			const (
				workspaceAID = "11111111-1111-4111-8111-111111111111"
				workspaceBID = "22222222-2222-4222-8222-222222222222"
				workspaceA   = "  workspace_id = \"" + workspaceAID + "\"\n"
				workspaceB   = "  workspace_id = \"" + workspaceBID + "\"\n"
			)
			config := func(workspaceAttr string) string {
				return guardrailPolicyStubConfig(srv.URL, tc.slug, tc.policyType,
					fmt.Sprintf("%s  name = \"stub %s policy\"\n%s", tc.attrs, tc.name, workspaceAttr))
			}

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: protoV6ProviderFactories(),
				Steps: []resource.TestStep{
					{
						Config: config(workspaceA),
						Check:  resource.TestCheckResourceAttr(addr, "workspace_id", workspaceAID),
					},
					{
						Config: config(workspaceB),
						ConfigPlanChecks: resource.ConfigPlanChecks{
							PreApply: []plancheck.PlanCheck{
								plancheck.ExpectResourceAction(addr, plancheck.ResourceActionDestroyBeforeCreate),
							},
						},
						Check: resource.TestCheckResourceAttr(addr, "workspace_id", workspaceBID),
					},
					{
						// The same configuration again: the stored workspace
						// and the planned one agree, so nothing may be
						// replaced.
						Config: config(workspaceB),
						ConfigPlanChecks: resource.ConfigPlanChecks{
							PreApply: []plancheck.PlanCheck{
								plancheck.ExpectResourceAction(addr, plancheck.ResourceActionNoop),
							},
						},
					},
					{
						Config:      config(""),
						ExpectError: regexp.MustCompile("workspace_id cannot be removed"),
					},
				},
			})

			if got, want := stub.createdScopes(tc.pathSlug), []string{workspaceAID, workspaceBID}; !reflect.DeepEqual(got, want) {
				t.Errorf("creates carried workspace_id %v, want %v: a replacement creates the policy in the new workspace after destroying it in the old one", got, want)
			}
			if got := stub.deleteScopes(); !containsString(got, workspaceAID) {
				t.Errorf("deletes carried workspace_id %v, want one naming workspaceAID: the destroy half of the replacement has to address the workspace the policy was in", got)
			}
			if got := stub.deleteCount(tc.pathSlug); got == 0 {
				t.Errorf("no DELETE reached the route for %s: a replacement the provider only planned leaves the policy behind", tc.pathSlug)
			}
		})
	}
}

// containsString reports whether want is among got.
func containsString(got []string, want string) bool {
	for _, v := range got {
		if v == want {
			return true
		}
	}
	return false
}

// TestStubGuardrailPolicyModerationRetiredConfigFields covers the three config
// fields the route retired. A policy created before the retirement still reads
// them back, so the provider has to ignore them on the read and never send them
// on a write: a write that carries one is answered 400, which is the failure this
// test pins. Measured on the workspace route 2026-11-23: a create carrying only
// the retired trio answers 400 with the message below, while the same create and
// update with the supported names answer 201 and 200.
func TestStubGuardrailPolicyModerationRetiredConfigFields(t *testing.T) {
	t.Setenv("TF_ACC", "1")

	srv, stub := newGuardrailPolicyStub(t)

	config := func(name string) string {
		return guardrailPolicyStubConfig(srv.URL, "moderation", "moderation", fmt.Sprintf(`
  config = {
    content_filter_builtins = [{
      action     = "block"
      slug       = "secrets"
      scan_scope = "all_messages"
    }]
  }
  name = %q
`, name))
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: config("stub moderation policy")},
			{
				// The stored policy now carries the retired fields, the way a
				// policy created before the retirement reads out.
				PreConfig: stub.seedRetiredModerationConfig,
				Config:    config("stub moderation policy renamed"),
			},
		},
	})

	body := stub.lastUpdate(t, "moderation")
	cfg, ok := body["config"].(map[string]any)
	if !ok {
		t.Fatalf("update sent config as %T, want an object", body["config"])
	}
	for _, field := range []string{"content_filter_patterns", "content_filter_blocks_requests", "pii_filters"} {
		if v, present := cfg[field]; present {
			t.Errorf("update sent config.%s=%v; the route retired the field and answers 400 for a body that carries it", field, v)
		}
	}
	if builtins, ok := cfg["content_filter_builtins"].([]any); !ok || len(builtins) != 1 {
		t.Errorf("update dropped config.content_filter_builtins, which is still configured: got %#v", cfg["content_filter_builtins"])
	}
	stub.mu.Lock()
	rejections := stub.retiredRejections
	stub.mu.Unlock()
	if rejections != 0 {
		t.Errorf("the stub answered the retired-field 400 %d times, so a write carried one of the three", rejections)
	}
}
