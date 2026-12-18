package acceptance

// Regression coverage for #1088. An in-place openrouter_workspace update used to plan its
// computed-only attributes as unknown, because generation emits no plan modifier for a
// Computed-only attribute. A dependent reading openrouter_workspace.<x>.id through
// RequiresReplaceIfConfigured (openrouter_guardrail, openrouter_byok_key) then planned a
// destroy-and-create, which is what the report describes as deleting the workspace's
// guardrails and BYOK keys and dropping every key assignment on the recreated guardrail.
//
// The assertions are on the plan, not on the applied state: the update response does carry
// these fields, so state was always correct and only the plan was destructive.
//
// Run: go test ./internal/acceptance -run TestStubWorkspaceIDStableAcrossUpdate -v

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

const (
	ws1088ID          = "0f4c1d76-1111-4a2b-9c3d-000000000108"
	ws1088GuardrailID = "8db5f6a2-2222-4c3d-8e4f-000000000108"
)

// stubWorkspace serves the workspace and guardrail routes a two-resource configuration
// touches, and nothing else: no model list, no assignments, no policy routes.
type stubWorkspace struct {
	mu        sync.Mutex
	workspace map[string]any
	guardrail map[string]any
	patches   int
}

func newStubWorkspace(t *testing.T) (*httptest.Server, *stubWorkspace) {
	t.Helper()
	s := &stubWorkspace{}
	srv := httptest.NewServer(http.HandlerFunc(s.serveHTTP))
	t.Cleanup(srv.Close)
	return srv, s
}

func (s *stubWorkspace) serveHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	write := func(status int, body any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	}
	decode := func() map[string]any {
		body := map[string]any{}
		_ = json.NewDecoder(r.Body).Decode(&body)
		return body
	}

	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/workspaces":
		body := decode()
		body["id"] = ws1088ID
		body["created_at"] = "2026-11-18T00:00:00Z"
		body["created_by"] = "user_stub"
		body["default_guardrail_id"] = "6f6d0c1a-3333-4e5f-9a0b-000000000108"
		body["updated_at"] = "2026-11-18T00:00:00Z"
		s.workspace = body
		write(http.StatusCreated, map[string]any{"data": s.workspace})

	case strings.HasPrefix(r.URL.Path, "/workspaces/") && s.workspace != nil:
		switch r.Method {
		case http.MethodGet:
			s.workspace["shadow_api_key_hash"] = stubShadowKeyHash
			write(http.StatusOK, map[string]any{"data": s.workspace})
		case http.MethodPatch:
			body := decode()
			if _, exists := body["shadow_api_key_hash"]; exists {
				writeAPIError(w, http.StatusForbidden, "Workspace updates must not write the shadow key")
				return
			}
			for k, v := range body {
				s.workspace[k] = v
			}
			// The updated row keeps its id, which is what the real route returns.
			s.workspace["updated_at"] = fmt.Sprintf("2026-11-18T00:%02d:00Z", s.patches+1)
			s.patches++
			write(http.StatusOK, map[string]any{"data": s.workspace})
		case http.MethodDelete:
			s.workspace = nil
			write(http.StatusOK, map[string]any{"deleted": true})
		}

	case r.Method == http.MethodPost && r.URL.Path == "/guardrails":
		body := decode()
		body["id"] = ws1088GuardrailID
		body["created_at"] = "2026-11-18T00:00:00Z"
		body["include_byok_in_budgets"] = false
		s.guardrail = body
		write(http.StatusCreated, map[string]any{"data": s.guardrail})

	case strings.HasPrefix(r.URL.Path, "/guardrails/") && s.guardrail != nil:
		switch r.Method {
		case http.MethodGet:
			write(http.StatusOK, map[string]any{"data": s.guardrail})
		case http.MethodDelete:
			s.guardrail = nil
			write(http.StatusOK, map[string]any{"deleted": true})
		}

	default:
		write(http.StatusNotFound, map[string]any{"error": map[string]any{"code": 404, "message": "not found"}})
	}
}

func (s *stubWorkspace) patchCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.patches
}

// TestStubWorkspaceIDStableAcrossUpdate changes only the workspace description in step two and
// asserts that the plan updates it in place, keeps its identity attributes known, and leaves the
// dependent guardrail untouched. Before the fix the guardrail plans Replace.
func TestStubWorkspaceIDStableAcrossUpdate(t *testing.T) {
	t.Setenv("TF_ACC", "1")

	srv, stub := newStubWorkspace(t)

	config := func(description string) string {
		return fmt.Sprintf(`
provider "openrouter" {
  server_url = %q
  api_key    = "stub-management-key"
}

resource "openrouter_workspace" "test" {
  slug        = "repro-ws"
  name        = "Repro"
  description = %q
}

resource "openrouter_guardrail" "test" {
  workspace_id = openrouter_workspace.test.id
  name         = "g"
}
`, srv.URL, description)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: config("a"),
			},
			{
				Config: config("b"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("openrouter_workspace.test", plancheck.ResourceActionUpdate),
						plancheck.ExpectKnownValue("openrouter_workspace.test", tfjsonpath.New("id"), knownvalue.StringExact(ws1088ID)),
						plancheck.ExpectKnownValue("openrouter_workspace.test", tfjsonpath.New("created_at"), knownvalue.StringExact("2026-11-18T00:00:00Z")),
						plancheck.ExpectKnownValue("openrouter_workspace.test", tfjsonpath.New("created_by"), knownvalue.StringExact("user_stub")),
						plancheck.ExpectKnownValue("openrouter_workspace.test", tfjsonpath.New("default_guardrail_id"), knownvalue.StringExact("6f6d0c1a-3333-4e5f-9a0b-000000000108")),
						plancheck.ExpectResourceAction("openrouter_guardrail.test", plancheck.ResourceActionNoop),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("openrouter_workspace.test", "shadow_api_key_hash", stubShadowKeyHash),
					func(*terraform.State) error {
						if n := stub.patchCount(); n != 1 {
							return fmt.Errorf("expected exactly one workspace PATCH, got %d", n)
						}
						return nil
					},
				),
			},
		},
	})
}
