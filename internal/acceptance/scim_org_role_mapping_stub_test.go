package acceptance

// Offline stub acceptance tests for:
// - data.openrouter_scim_group_mappings
// - data.openrouter_scim_organization_role_mappings
// - resource openrouter_scim_organization_role_mapping
//
// Run: go test ./internal/acceptance -run "TestStubScim(GroupMappings|OrganizationRoleMapping)" -v

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
)

type scimOrgRoleMappingStub struct {
	mu                 sync.Mutex
	roleMappingEnabled bool
	mappings           []map[string]any
	nextID             int
	blockDeleteLastAdm bool

	// listUnavailable makes the list route answer 404, as a route that is
	// unavailable for the organization would, while every mapping stays in place.
	listUnavailable bool
}

func newScimOrgRoleMappingStub(t *testing.T) (*httptest.Server, *scimOrgRoleMappingStub) {
	t.Helper()
	s := &scimOrgRoleMappingStub{
		roleMappingEnabled: true,
		mappings:           []map[string]any{},
		nextID:             1,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/scim/group-mappings", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		all := []map[string]any{
			{
				"id":              "sgm_stub_1",
				"organization_id": "org_stub",
				"scim_group_id":   "group_stub_1",
				"workspace_id":    "ws_stub_1",
				"role":            "member",
				"created_at":      "2026-11-02T00:00:00Z",
				"updated_at":      "2026-11-02T00:00:00Z",
			},
			{
				"id":              "sgm_stub_2",
				"organization_id": "org_stub",
				"scim_group_id":   "group_stub_2",
				"workspace_id":    "ws_stub_2",
				"role":            "admin",
				"created_at":      "2026-11-03T00:00:00Z",
				"updated_at":      "2026-11-03T00:00:00Z",
			},
		}
		offset := 0
		if raw := r.URL.Query().Get("offset"); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n > 0 {
				offset = n
			}
		}
		// Return one item per page so the test exercises multi-page Next() pagination.
		page := []map[string]any{}
		if offset < len(all) {
			page = all[offset : offset+1]
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data":        page,
			"total_count": len(all),
		})
	})

	mux.HandleFunc("/scim/organization-role-mappings", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			s.mu.Lock()
			if s.listUnavailable {
				s.mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":{"code":404,"message":"Resource not found"}}`))
				return
			}
			data := make([]map[string]any, len(s.mappings))
			copy(data, s.mappings)
			enabled := s.roleMappingEnabled
			s.mu.Unlock()

			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data":                 data,
				"role_mapping_enabled": enabled,
				"total_count":          len(data),
			})

		case http.MethodPost:
			s.mu.Lock()
			defer s.mu.Unlock()
			if !s.roleMappingEnabled {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"error":{"code":409,"message":"Organization role mapping is not enabled for this SCIM directory"}}`))
				return
			}
			body, _ := io.ReadAll(r.Body)
			var req map[string]any
			if err := json.Unmarshal(body, &req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			id := fmt.Sprintf("orm_stub_%d", s.nextID)
			s.nextID++
			m := map[string]any{
				"id":                      id,
				"scim_group_id":           req["scim_group_id"],
				"scim_group_display_name": "Engineering",
				"role":                    req["role"],
				"precedence":              len(s.mappings),
				"created_at":              "2026-12-01T00:00:00Z",
				"updated_at":              "2026-12-01T00:00:00Z",
			}
			s.mappings = append(s.mappings, m)

			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"data": m})

		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})

	mux.HandleFunc("/scim/organization-role-mappings/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		id := strings.TrimPrefix(r.URL.Path, "/scim/organization-role-mappings/")

		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.roleMappingEnabled {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":{"code":409,"message":"Organization role mapping is not enabled for this SCIM directory"}}`))
			return
		}
		idx := -1
		adminCount := 0
		for i, m := range s.mappings {
			if m["role"] == "admin" {
				adminCount++
			}
			if m["id"] == id {
				idx = i
			}
		}
		if idx == -1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":404,"message":"SCIM organization role mapping not found"}}`))
			return
		}
		if s.blockDeleteLastAdm && s.mappings[idx]["role"] == "admin" && adminCount <= 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":{"code":409,"message":"Cannot delete the last admin organization role mapping"}}`))
			return
		}
		s.mappings = append(s.mappings[:idx], s.mappings[idx+1:]...)

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"deleted":true}`))
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, s
}

func TestStubScimGroupMappingsDataSource(t *testing.T) {
	t.Setenv("TF_ACC", "1")
	srv, _ := newScimOrgRoleMappingStub(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
provider "openrouter" {
  api_key    = "sk-or-mgmt-stub"
  server_url = %q
}

data "openrouter_scim_group_mappings" "all" {}
`, srv.URL),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.openrouter_scim_group_mappings.all", "total_count", "2"),
					resource.TestCheckResourceAttr("data.openrouter_scim_group_mappings.all", "data.#", "2"),
					resource.TestCheckResourceAttr("data.openrouter_scim_group_mappings.all", "data.0.id", "sgm_stub_1"),
					resource.TestCheckResourceAttr("data.openrouter_scim_group_mappings.all", "data.0.scim_group_id", "group_stub_1"),
					resource.TestCheckResourceAttr("data.openrouter_scim_group_mappings.all", "data.0.workspace_id", "ws_stub_1"),
					resource.TestCheckResourceAttr("data.openrouter_scim_group_mappings.all", "data.0.role", "member"),
					resource.TestCheckResourceAttr("data.openrouter_scim_group_mappings.all", "data.1.id", "sgm_stub_2"),
					resource.TestCheckResourceAttr("data.openrouter_scim_group_mappings.all", "data.1.role", "admin"),
				),
			},
		},
	})
}

func TestStubScimOrganizationRoleMappingLifecycleAndDataSource(t *testing.T) {
	t.Setenv("TF_ACC", "1")
	srv, stub := newScimOrgRoleMappingStub(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
provider "openrouter" {
  api_key    = "sk-or-mgmt-stub"
  server_url = %q
}

resource "openrouter_scim_organization_role_mapping" "test" {
  scim_group_id = "group_stub_1"
  role          = "member"
}

data "openrouter_scim_organization_role_mappings" "all" {
  depends_on = [openrouter_scim_organization_role_mapping.test]
}
`, srv.URL),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("openrouter_scim_organization_role_mapping.test", "id", "orm_stub_1"),
					resource.TestCheckResourceAttr("openrouter_scim_organization_role_mapping.test", "scim_group_id", "group_stub_1"),
					resource.TestCheckResourceAttr("openrouter_scim_organization_role_mapping.test", "scim_group_display_name", "Engineering"),
					resource.TestCheckResourceAttr("openrouter_scim_organization_role_mapping.test", "role", "member"),
					resource.TestCheckResourceAttr("openrouter_scim_organization_role_mapping.test", "precedence", "0"),
					resource.TestCheckResourceAttr("data.openrouter_scim_organization_role_mappings.all", "role_mapping_enabled", "true"),
					resource.TestCheckResourceAttr("data.openrouter_scim_organization_role_mappings.all", "total_count", "1"),
					resource.TestCheckResourceAttr("data.openrouter_scim_organization_role_mappings.all", "data.0.id", "orm_stub_1"),
				),
			},
			{
				ResourceName:      "openrouter_scim_organization_role_mapping.test",
				ImportState:       true,
				ImportStateVerify: true,
			},
			// Changing role forces replacement.
			{
				Config: fmt.Sprintf(`
provider "openrouter" {
  api_key    = "sk-or-mgmt-stub"
  server_url = %q
}

resource "openrouter_scim_organization_role_mapping" "test" {
  scim_group_id = "group_stub_1"
  role          = "admin"
}
`, srv.URL),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("openrouter_scim_organization_role_mapping.test", "id", "orm_stub_2"),
					resource.TestCheckResourceAttr("openrouter_scim_organization_role_mapping.test", "role", "admin"),
				),
			},
			// viewer passes the validator, and both the resource read and the
			// data source decode it. The data source sees one mapping, so the
			// replaced admin mapping was deleted.
			{
				Config: fmt.Sprintf(`
provider "openrouter" {
  api_key    = "sk-or-mgmt-stub"
  server_url = %q
}

resource "openrouter_scim_organization_role_mapping" "test" {
  scim_group_id = "group_stub_1"
  role          = "viewer"
}

data "openrouter_scim_organization_role_mappings" "all" {
  depends_on = [openrouter_scim_organization_role_mapping.test]
}
`, srv.URL),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("openrouter_scim_organization_role_mapping.test", plancheck.ResourceActionDestroyBeforeCreate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("openrouter_scim_organization_role_mapping.test", "id", "orm_stub_3"),
					resource.TestCheckResourceAttr("openrouter_scim_organization_role_mapping.test", "role", "viewer"),
					resource.TestCheckResourceAttr("data.openrouter_scim_organization_role_mappings.all", "data.#", "1"),
					resource.TestCheckResourceAttr("data.openrouter_scim_organization_role_mappings.all", "data.0.id", "orm_stub_3"),
					resource.TestCheckResourceAttr("data.openrouter_scim_organization_role_mappings.all", "data.0.role", "viewer"),
				),
			},
		},
	})

	stub.mu.Lock()
	defer stub.mu.Unlock()
	if len(stub.mappings) != 0 {
		t.Fatalf("expected all mappings to be deleted on destroy, got %d remaining", len(stub.mappings))
	}
}

func TestStubScimOrganizationRoleMappingRejectsUnknownRoleAtPlan(t *testing.T) {
	t.Setenv("TF_ACC", "1")
	srv, stub := newScimOrgRoleMappingStub(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
provider "openrouter" {
  api_key    = "sk-or-mgmt-stub"
  server_url = %q
}

resource "openrouter_scim_organization_role_mapping" "test" {
  scim_group_id = "group_stub_1"
  role          = "owner"
}
`, srv.URL),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Attribute role value must be one of`),
			},
		},
	})

	stub.mu.Lock()
	defer stub.mu.Unlock()
	if stub.nextID != 1 {
		t.Fatalf("want no create for an invalid role, got %d", stub.nextID-1)
	}
}

func TestStubScimOrganizationRoleMappingConflictWhenDisabled(t *testing.T) {
	t.Setenv("TF_ACC", "1")
	srv, stub := newScimOrgRoleMappingStub(t)
	stub.roleMappingEnabled = false

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
provider "openrouter" {
  api_key    = "sk-or-mgmt-stub"
  server_url = %q
}

resource "openrouter_scim_organization_role_mapping" "test" {
  scim_group_id = "group_stub_1"
  role          = "admin"
}
`, srv.URL),
				ExpectError: regexp.MustCompile(`Organization role mapping is not enabled`),
			},
		},
	})
}

func TestStubScimOrganizationRoleMappingLastAdminConflict(t *testing.T) {
	t.Setenv("TF_ACC", "1")
	srv, stub := newScimOrgRoleMappingStub(t)
	stub.blockDeleteLastAdm = true

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
provider "openrouter" {
  api_key    = "sk-or-mgmt-stub"
  server_url = %q
}

resource "openrouter_scim_organization_role_mapping" "admin" {
  scim_group_id = "group_admins"
  role          = "admin"
}
`, srv.URL),
				Check: resource.TestCheckResourceAttr("openrouter_scim_organization_role_mapping.admin", "role", "admin"),
			},
			// Deleting the sole admin mapping returns 409.
			{
				Config: fmt.Sprintf(`
provider "openrouter" {
  api_key    = "sk-or-mgmt-stub"
  server_url = %q
}
`, srv.URL),
				ExpectError: regexp.MustCompile(`Cannot delete the last admin`),
			},
			// Allow test-end cleanup once the 409 has been verified.
			{
				PreConfig: func() {
					stub.mu.Lock()
					stub.blockDeleteLastAdm = false
					stub.mu.Unlock()
				},
				Config: fmt.Sprintf(`
provider "openrouter" {
  api_key    = "sk-or-mgmt-stub"
  server_url = %q
}
`, srv.URL),
			},
		},
	})
}

// A 404 from the list route is not evidence that this mapping is gone: a deleted
// mapping is simply missing from a 200 list. Reading that 404 as absence would
// drop the resource from state, and the next apply would POST a mapping that
// still exists.
func TestStubScimOrganizationRoleMappingList404IsNotAbsence(t *testing.T) {
	t.Setenv("TF_ACC", "1")
	srv, stub := newScimOrgRoleMappingStub(t)

	cfg := fmt.Sprintf(`
provider "openrouter" {
  api_key    = "sk-or-mgmt-stub"
  server_url = %q
}

resource "openrouter_scim_organization_role_mapping" "test" {
  scim_group_id = "group_stub_1"
  role          = "member"
}
`, srv.URL)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: cfg,
				Check:  resource.TestCheckResourceAttr("openrouter_scim_organization_role_mapping.test", "id", "orm_stub_1"),
			},
			{
				// Terraform refreshes before it plans, so this 404 lands on the
				// read that decides whether the resource is still there.
				PreConfig: func() {
					stub.mu.Lock()
					stub.listUnavailable = true
					stub.mu.Unlock()
				},
				Config:      cfg,
				ExpectError: regexp.MustCompile(`failed to list SCIM organization role mappings`),
			},
			{
				// Once the route answers again, the same mapping is still in
				// state: no second POST, so the id is unchanged.
				PreConfig: func() {
					stub.mu.Lock()
					stub.listUnavailable = false
					stub.mu.Unlock()
				},
				Config: cfg,
				Check:  resource.TestCheckResourceAttr("openrouter_scim_organization_role_mapping.test", "id", "orm_stub_1"),
			},
		},
	})

	stub.mu.Lock()
	defer stub.mu.Unlock()
	if stub.nextID != 2 {
		t.Fatalf("want exactly one create, got %d", stub.nextID-1)
	}
}
