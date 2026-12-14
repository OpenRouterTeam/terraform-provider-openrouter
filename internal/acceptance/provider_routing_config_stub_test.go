package acceptance

// Offline acceptance coverage for the workspace provider-routing resource and
// its singular and plural data sources. The fixture enforces PATCH omission
// versus null, optimistic concurrency, create preflight, import, drift, and
// workspace-selector behavior without credentials or network access.
//
// Run: env -u TF_ACC -u OPENROUTER_MANAGEMENT_KEY go test ./internal/acceptance -run TestStubProviderRoutingConfig -v

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"sort"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

const (
	stubRoutingWorkspaceSlug    = "team-platform"
	stubRoutingWorkspaceID      = "550e8400-e29b-41d4-a716-446655440000"
	stubRoutingWorkspaceUpperID = "550E8400-E29B-41D4-A716-446655440000"
	stubRoutingWorkspaceBID     = "660e8400-e29b-41d4-a716-446655440001"
	stubRoutingConfigID         = "7f1d9c6a-8c34-4a5b-9e8e-1f6d0b4e2a11"
	stubRoutingCreatedAt        = "2026-04-01T12:00:00Z"

	stubRoutingForbiddenReason = "Only management keys can perform this operation"
	stubRoutingConflictReason  = "Routing configuration changed since it was read"
)

type routingConfigRecord struct {
	selector          string
	workspaceID       string
	id                string
	defaultRoutes     any
	models            map[string]any
	requestOverrides  any
	problems          []any
	problemsTruncated bool
	createdAt         string
	updatedAt         string
	exists            bool
}

type routingPatchRecord struct {
	workspaceID string
	body        map[string]any
}

type routingDeleteRecord struct {
	workspaceID string
	updatedAt   string
}

type providerRoutingConfigStub struct {
	mu sync.Mutex

	configs  map[string]*routingConfigRecord
	patches  []routingPatchRecord
	deletes  []routingDeleteRecord
	gets     []string
	revision int

	forbidGets        bool
	conflictNextPatch bool
	failNextPatch     bool
	conflictDeletes   bool
	deleteReturns404  bool
}

func newProviderRoutingConfigStub(t *testing.T) (*httptest.Server, *providerRoutingConfigStub) {
	t.Helper()

	s := &providerRoutingConfigStub{configs: map[string]*routingConfigRecord{}}
	writeJSON := func(w http.ResponseWriter, status int, body any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	}
	writeError := func(w http.ResponseWriter, status int, reason string) {
		writeJSON(w, status, map[string]any{
			"error": map[string]any{"code": status, "message": reason},
		})
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /routing/provider-configs", func(w http.ResponseWriter, _ *http.Request) {
		s.mu.Lock()
		selectors := make([]string, 0, len(s.configs))
		for selector, cfg := range s.configs {
			if cfg.exists {
				selectors = append(selectors, selector)
			}
		}
		sort.Strings(selectors)
		data := make([]any, 0, len(selectors))
		for _, selector := range selectors {
			data = append(data, routingSummary(s.configs[selector]))
		}
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"data": data})
	})

	mux.HandleFunc("GET /routing/provider-configs/{workspace_id}", func(w http.ResponseWriter, r *http.Request) {
		workspaceID := r.PathValue("workspace_id")
		s.mu.Lock()
		s.gets = append(s.gets, workspaceID)
		forbidden := s.forbidGets
		cfg := s.lookupLocked(workspaceID)
		var data map[string]any
		if cfg != nil && cfg.exists {
			data = routingDetail(cfg)
		}
		s.mu.Unlock()

		if forbidden {
			writeError(w, http.StatusForbidden, stubRoutingForbiddenReason)
			return
		}
		if data == nil {
			writeError(w, http.StatusNotFound, "Provider routing configuration not found")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": data})
	})

	mux.HandleFunc("PATCH /routing/provider-configs/{workspace_id}", func(w http.ResponseWriter, r *http.Request) {
		workspaceID := r.PathValue("workspace_id")
		body := map[string]any{}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeError(w, http.StatusBadRequest, "Invalid JSON body")
			return
		}

		s.mu.Lock()
		s.patches = append(s.patches, routingPatchRecord{workspaceID: workspaceID, body: cloneJSONMap(body)})
		if s.failNextPatch {
			s.failNextPatch = false
			s.mu.Unlock()
			writeError(w, http.StatusInternalServerError, "Temporary routing API failure")
			return
		}
		if s.conflictNextPatch {
			s.conflictNextPatch = false
			s.mu.Unlock()
			writeError(w, http.StatusConflict, stubRoutingConflictReason)
			return
		}

		cfg := s.lookupLocked(workspaceID)
		if cfg != nil && cfg.exists {
			updatedAt, _ := body["updated_at"].(string)
			if updatedAt == "" || updatedAt != cfg.updatedAt {
				s.mu.Unlock()
				writeError(w, http.StatusConflict, stubRoutingConflictReason)
				return
			}
		} else {
			cfg = &routingConfigRecord{
				selector:         workspaceID,
				workspaceID:      canonicalRoutingWorkspaceID(workspaceID),
				id:               routingConfigID(workspaceID),
				defaultRoutes:    nil,
				models:           map[string]any{},
				requestOverrides: nil,
				createdAt:        stubRoutingCreatedAt,
				exists:           true,
			}
			s.configs[workspaceID] = cfg
		}

		if value, ok := body["default"]; ok {
			cfg.defaultRoutes = cloneJSON(value)
		}
		if value, ok := body["models"]; ok {
			if value == nil {
				cfg.models = map[string]any{}
			} else {
				cfg.models, _ = cloneJSON(value).(map[string]any)
			}
		}
		if value, ok := body["request_overrides"]; ok {
			cfg.requestOverrides = cloneJSON(value)
		}
		if cfg.defaultRoutes == nil && len(cfg.models) == 0 && cfg.requestOverrides == nil {
			s.mu.Unlock()
			writeError(w, http.StatusBadRequest, "At least one routing section must remain")
			return
		}

		s.revision++
		cfg.updatedAt = fmt.Sprintf("2026-04-02T15:%02d:00Z", s.revision)
		data := routingDetail(cfg)
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"data": data})
	})

	mux.HandleFunc("DELETE /routing/provider-configs/{workspace_id}", func(w http.ResponseWriter, r *http.Request) {
		workspaceID := r.PathValue("workspace_id")
		updatedAt := r.URL.Query().Get("updated_at")

		s.mu.Lock()
		s.deletes = append(s.deletes, routingDeleteRecord{workspaceID: workspaceID, updatedAt: updatedAt})
		cfg := s.lookupLocked(workspaceID)
		force404 := s.deleteReturns404
		conflict := s.conflictDeletes
		if force404 && cfg != nil {
			cfg.exists = false
		}
		if force404 || cfg == nil || !cfg.exists {
			s.mu.Unlock()
			writeError(w, http.StatusNotFound, "Provider routing configuration not found")
			return
		}
		if conflict || updatedAt == "" || updatedAt != cfg.updatedAt {
			s.mu.Unlock()
			writeError(w, http.StatusConflict, stubRoutingConflictReason)
			return
		}
		cfg.exists = false
		id := cfg.id
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
	})

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// These tests deliberately configure no api_key and clear the environment
		// fallback. Rejecting a credential here prevents accidental dependence on
		// a developer's management key.
		if auth := r.Header.Get("Authorization"); auth != "" {
			writeError(w, http.StatusBadRequest, "stub requests must be unauthenticated")
			return
		}
		mux.ServeHTTP(w, r)
	})

	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv, s
}

func canonicalRoutingWorkspaceID(selector string) string {
	if selector == stubRoutingWorkspaceSlug {
		return stubRoutingWorkspaceID
	}
	return selector
}

func routingConfigID(selector string) string {
	if selector == stubRoutingWorkspaceSlug || selector == stubRoutingWorkspaceID {
		return stubRoutingConfigID
	}
	return "8f1d9c6a-8c34-4a5b-9e8e-1f6d0b4e2a12"
}

func (s *providerRoutingConfigStub) lookupLocked(workspaceID string) *routingConfigRecord {
	if cfg := s.configs[workspaceID]; cfg != nil {
		return cfg
	}
	for _, cfg := range s.configs {
		if cfg.workspaceID == workspaceID {
			return cfg
		}
	}
	return nil
}

func routingSummary(cfg *routingConfigRecord) map[string]any {
	return map[string]any{
		"id":                cfg.id,
		"workspace_id":      cfg.workspaceID,
		"default":           cloneJSON(cfg.defaultRoutes),
		"models":            cloneJSON(cfg.models),
		"request_overrides": cloneJSON(cfg.requestOverrides),
		"created_at":        cfg.createdAt,
		"updated_at":        cfg.updatedAt,
	}
}

func routingDetail(cfg *routingConfigRecord) map[string]any {
	out := routingSummary(cfg)
	problems := cfg.problems
	if problems == nil {
		problems = []any{}
	}
	out["problems"] = cloneJSON(problems)
	out["problems_truncated"] = cfg.problemsTruncated
	return out
}

func cloneJSON(value any) any {
	if value == nil {
		return nil
	}
	raw, _ := json.Marshal(value)
	var out any
	_ = json.Unmarshal(raw, &out)
	return out
}

func cloneJSONMap(value map[string]any) map[string]any {
	out, _ := cloneJSON(value).(map[string]any)
	return out
}

func (s *providerRoutingConfigStub) seed(workspaceID string, sections map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.revision++
	cfg := &routingConfigRecord{
		selector:         workspaceID,
		workspaceID:      canonicalRoutingWorkspaceID(workspaceID),
		id:               routingConfigID(workspaceID),
		defaultRoutes:    nil,
		models:           map[string]any{},
		requestOverrides: nil,
		createdAt:        stubRoutingCreatedAt,
		updatedAt:        fmt.Sprintf("2026-04-02T15:%02d:00Z", s.revision),
		exists:           true,
	}
	if value, ok := sections["default"]; ok {
		cfg.defaultRoutes = cloneJSON(value)
	}
	if value, ok := sections["models"]; ok && value != nil {
		cfg.models, _ = cloneJSON(value).(map[string]any)
	}
	if value, ok := sections["request_overrides"]; ok {
		cfg.requestOverrides = cloneJSON(value)
	}
	s.configs[workspaceID] = cfg
}

func (s *providerRoutingConfigStub) remove(workspaceID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cfg := s.lookupLocked(workspaceID); cfg != nil {
		cfg.exists = false
	}
}

func (s *providerRoutingConfigStub) rejectNextPatch() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.conflictNextPatch = true
}

func (s *providerRoutingConfigStub) forbidReads(forbid bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.forbidGets = forbid
}

func (s *providerRoutingConfigStub) rejectDeletes(reject bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.conflictDeletes = reject
}

func (s *providerRoutingConfigStub) setProblems(workspaceID string, problems []any, truncated bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg := s.lookupLocked(workspaceID)
	if cfg == nil {
		panic("setProblems called before seed")
	}
	cfg.problems, _ = cloneJSON(problems).([]any)
	cfg.problemsTruncated = truncated
}

func (s *providerRoutingConfigStub) return404OnDelete() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deleteReturns404 = true
}

func (s *providerRoutingConfigStub) patchRecords() []routingPatchRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]routingPatchRecord, len(s.patches))
	for i, patch := range s.patches {
		out[i] = routingPatchRecord{workspaceID: patch.workspaceID, body: cloneJSONMap(patch.body)}
	}
	return out
}

func (s *providerRoutingConfigStub) deleteRecords() []routingDeleteRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]routingDeleteRecord(nil), s.deletes...)
}

func (s *providerRoutingConfigStub) getRecords() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.gets...)
}

func routingStubProviderBlock(serverURL string) string {
	return fmt.Sprintf(`
provider "openrouter" {
  server_url = %q
}
`, serverURL)
}

func routingResourceConfig(serverURL, workspaceID, sections string) string {
	return routingStubProviderBlock(serverURL) + fmt.Sprintf(`
resource "openrouter_workspace_routing_config" "test" {
  workspace_id = %q
%s}
`, workspaceID, sections)
}

const routingFullSections = `  default = [
    { provider = "anthropic", type = "public" },
    { split = [
      { provider = "anthropic", type = "byok", share = 70 },
      { provider = "amazon-bedrock", type = "byok", share = 30 },
    ] },
  ]
  models = {
    "model/slug" = {
      entries = [
        { provider = "anthropic", type = "public" },
        { split = [
          { provider = "anthropic", type = "byok", share = 70 },
          { provider = "amazon-bedrock", type = "byok", share = 30 },
        ] },
      ]
    }
  }
  request_overrides = {
    default_action = "ignore"
    fields = {
      "provider.order" = "reject"
    }
  }
`

const routingModelsAndOverridesSections = `  models = {
    "model/slug" = {
      entries = [
        { provider = "anthropic", type = "public" },
        { split = [
          { provider = "anthropic", type = "byok", share = 70 },
          { provider = "amazon-bedrock", type = "byok", share = 30 },
        ] },
      ]
    }
  }
  request_overrides = {
    default_action = "ignore"
    fields = { "provider.order" = "reject" }
  }
`

const routingOverridesOnlySections = `  request_overrides = {
    default_action = "ignore"
    fields = { "provider.order" = "reject" }
  }
`

const routingEmptyOverridesSections = `  request_overrides = {
    default_action = "ignore"
    fields = {}
  }
`

const routingDefaultAndOverridesSections = `  default = [
    { provider = "anthropic", type = "public" },
    { split = [
      { provider = "anthropic", type = "byok", share = 70 },
      { provider = "amazon-bedrock", type = "byok", share = 30 },
    ] },
  ]
  request_overrides = {
    default_action = "ignore"
    fields = { "provider.order" = "reject" }
  }
`

const routingDefaultOnlySections = `  default = [
    { provider = "anthropic", type = "public" },
    { split = [
      { provider = "anthropic", type = "byok", share = 70 },
      { provider = "amazon-bedrock", type = "byok", share = 30 },
    ] },
  ]
`

func routingFullJSONSections() map[string]any {
	split := []any{
		map[string]any{"provider": "anthropic", "type": "byok", "share": float64(70)},
		map[string]any{"provider": "amazon-bedrock", "type": "byok", "share": float64(30)},
	}
	routes := []any{
		map[string]any{"provider": "anthropic", "type": "public"},
		map[string]any{"split": split},
	}
	return map[string]any{
		"default": cloneJSON(routes),
		"models": map[string]any{
			"model/slug": cloneJSON(routes),
		},
		"request_overrides": map[string]any{
			"default_action": "ignore",
			"fields":         map[string]any{"provider.order": "reject"},
		},
	}
}

func prepareOfflineRoutingTest(t *testing.T) {
	t.Helper()
	t.Setenv("OPENROUTER_MANAGEMENT_KEY", "")
}

func TestStubProviderRoutingConfigLifecyclePatchSemanticsAndImport(t *testing.T) {
	prepareOfflineRoutingTest(t)
	srv, stub := newProviderRoutingConfigStub(t)
	addr := "openrouter_workspace_routing_config.test"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: routingResourceConfig(srv.URL, stubRoutingWorkspaceID, routingFullSections),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "workspace_id", stubRoutingWorkspaceID),
					resource.TestCheckResourceAttr(addr, "id", stubRoutingConfigID),
					resource.TestCheckResourceAttr(addr, "created_at", stubRoutingCreatedAt),
					resource.TestCheckResourceAttrSet(addr, "updated_at"),
					resource.TestCheckResourceAttr(addr, "default.0.provider", "anthropic"),
					resource.TestCheckResourceAttr(addr, "default.1.split.0.share", "70"),
					resource.TestCheckResourceAttr(addr, "default.1.split.1.provider", "amazon-bedrock"),
					resource.TestCheckResourceAttr(addr, "models.%", "1"),
					resource.TestCheckResourceAttr(addr, "models.model/slug.entries.0.provider", "anthropic"),
					resource.TestCheckResourceAttr(addr, "models.model/slug.entries.1.split.0.share", "70"),
					resource.TestCheckResourceAttr(addr, "models.model/slug.entries.1.split.1.provider", "amazon-bedrock"),
					resource.TestCheckResourceAttr(addr, "request_overrides.default_action", "ignore"),
					resource.TestCheckResourceAttr(addr, "problems.#", "0"),
					resource.TestCheckResourceAttr(addr, "problems_truncated", "false"),
				),
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateId:     stubRoutingWorkspaceID,
				ImportStateVerify: true,
			},
			{
				Config: routingResourceConfig(srv.URL, stubRoutingWorkspaceID, routingModelsAndOverridesSections),
				Check:  resource.TestCheckResourceAttr(addr, "workspace_id", stubRoutingWorkspaceID),
			},
			{
				Config: routingResourceConfig(srv.URL, stubRoutingWorkspaceID, routingOverridesOnlySections),
				Check:  resource.TestCheckResourceAttr(addr, "models.%", "0"),
			},
			{
				Config: routingResourceConfig(srv.URL, stubRoutingWorkspaceID, routingDefaultAndOverridesSections),
				Check:  resource.TestCheckResourceAttr(addr, "default.1.split.1.share", "30"),
			},
			{
				Config: routingResourceConfig(srv.URL, stubRoutingWorkspaceID, routingDefaultOnlySections),
				Check:  resource.TestCheckResourceAttr(addr, "default.1.split.0.share", "70"),
			},
		},
	})

	patches := stub.patchRecords()
	if len(patches) != 5 {
		t.Fatalf("PATCH count = %d, want 5: %#v", len(patches), patches)
	}
	full := routingFullJSONSections()
	wantBodies := []map[string]any{
		full,
		{"default": nil, "updated_at": "2026-04-02T15:01:00Z"},
		{"models": nil, "updated_at": "2026-04-02T15:02:00Z"},
		{"default": full["default"], "updated_at": "2026-04-02T15:03:00Z"},
		{"request_overrides": nil, "updated_at": "2026-04-02T15:04:00Z"},
	}
	for i, patch := range patches {
		if patch.workspaceID != stubRoutingWorkspaceID {
			t.Errorf("PATCH %d workspace = %q, want the configured UUID %q", i, patch.workspaceID, stubRoutingWorkspaceID)
		}
		if !reflect.DeepEqual(patch.body, wantBodies[i]) {
			t.Errorf("PATCH %d body = %#v, want exactly %#v", i, patch.body, wantBodies[i])
		}
	}

	deletes := stub.deleteRecords()
	if len(deletes) != 1 {
		t.Fatalf("DELETE count = %d, want 1: %#v", len(deletes), deletes)
	}
	if got := deletes[0]; got.workspaceID != stubRoutingWorkspaceID || got.updatedAt != "2026-04-02T15:05:00Z" {
		t.Errorf("DELETE = %#v, want UUID %q with latest updated_at", got, stubRoutingWorkspaceID)
	}
}

func TestStubProviderRoutingConfigEmptyOverrideFields(t *testing.T) {
	prepareOfflineRoutingTest(t)
	srv, stub := newProviderRoutingConfigStub(t)
	addr := "openrouter_workspace_routing_config.test"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{{
			Config: routingResourceConfig(srv.URL, stubRoutingWorkspaceID, routingEmptyOverridesSections),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(addr, "request_overrides.default_action", "ignore"),
				resource.TestCheckResourceAttr(addr, "request_overrides.fields.%", "0"),
			),
		}},
	})

	patches := stub.patchRecords()
	if len(patches) != 1 {
		t.Fatalf("PATCH count = %d, want 1: %#v", len(patches), patches)
	}
	want := map[string]any{"request_overrides": map[string]any{"default_action": "ignore", "fields": map[string]any{}}}
	if !reflect.DeepEqual(patches[0].body, want) {
		t.Errorf("PATCH body = %#v, want exactly %#v", patches[0].body, want)
	}
}

func TestStubProviderRoutingConfigDoesNotRetryCreate(t *testing.T) {
	prepareOfflineRoutingTest(t)
	srv, stub := newProviderRoutingConfigStub(t)
	stub.mu.Lock()
	stub.failNextPatch = true
	stub.mu.Unlock()
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{{
			Config:      routingResourceConfig(srv.URL, stubRoutingWorkspaceID, routingDefaultOnlySections),
			ExpectError: regexp.MustCompile(`(?s)500.*Temporary routing API failure`),
		}},
	})
	if count := len(stub.patchRecords()); count != 1 {
		t.Fatalf("create sent %d PATCH requests, want 1", count)
	}
}

func TestStubProviderRoutingConfigDoesNotRetryUpdate(t *testing.T) {
	prepareOfflineRoutingTest(t)
	srv, stub := newProviderRoutingConfigStub(t)
	const addr = "openrouter_workspace_routing_config.test"
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: routingResourceConfig(srv.URL, stubRoutingWorkspaceID, routingDefaultOnlySections)},
			{
				Config: routingResourceConfig(srv.URL, stubRoutingWorkspaceID, routingDefaultAndOverridesSections),
				PreConfig: func() {
					stub.mu.Lock()
					defer stub.mu.Unlock()
					stub.failNextPatch = true
				},
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectKnownValue(addr, tfjsonpath.New("id"), knownvalue.StringExact(stubRoutingConfigID)),
					plancheck.ExpectKnownValue(addr, tfjsonpath.New("created_at"), knownvalue.StringExact(stubRoutingCreatedAt)),
				}},
				ExpectError: regexp.MustCompile(`(?s)500.*Temporary routing API failure`),
			},
		},
	})
	if count := len(stub.patchRecords()); count != 2 {
		t.Fatalf("create and update sent %d PATCH requests, want 2", count)
	}
}

func TestStubProviderRoutingConfigDataSourcesPreserveEmptyModelsMap(t *testing.T) {
	prepareOfflineRoutingTest(t)
	srv, stub := newProviderRoutingConfigStub(t)
	stub.seed(stubRoutingWorkspaceID, map[string]any{"default": routingFullJSONSections()["default"]})
	config := routingStubProviderBlock(srv.URL) + fmt.Sprintf(`
data "openrouter_workspace_routing_config" "one" {
  workspace_id = %q
}
data "openrouter_workspace_routing_configs" "all" {}
output "detail_model_count" {
  value = length(keys(data.openrouter_workspace_routing_config.one.models))
}
output "list_model_count" {
  value = length(keys(data.openrouter_workspace_routing_configs.all.data[0].models))
}`, stubRoutingWorkspaceID)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{{
			Config: config,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckOutput("detail_model_count", "0"),
				resource.TestCheckOutput("list_model_count", "0"),
			),
		}},
	})
}

func TestStubProviderRoutingConfigCreatePreflightsAndRefusesExisting(t *testing.T) {
	prepareOfflineRoutingTest(t)
	srv, stub := newProviderRoutingConfigStub(t)
	stub.seed(stubRoutingWorkspaceID, map[string]any{"default": routingFullJSONSections()["default"]})

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config:      routingResourceConfig(srv.URL, stubRoutingWorkspaceID, routingDefaultOnlySections),
				ExpectError: regexp.MustCompile(`(?is)(already exists.*import|import.*already exists)`),
			},
		},
	})

	if got := stub.getRecords(); !reflect.DeepEqual(got, []string{stubRoutingWorkspaceID}) {
		t.Errorf("create preflight GET workspaces = %v, want exactly [%q]", got, stubRoutingWorkspaceID)
	}
	if got := len(stub.patchRecords()); got != 0 {
		t.Fatalf("create sent %d PATCH request(s) after preflight found an existing config; want 0", got)
	}
}

func TestStubProviderRoutingConfigRejectsAllOptionalSectionsOmitted(t *testing.T) {
	prepareOfflineRoutingTest(t)
	srv, stub := newProviderRoutingConfigStub(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config:      routingResourceConfig(srv.URL, stubRoutingWorkspaceID, ""),
				ExpectError: regexp.MustCompile(`(?is)at least one.*(default|models|request_overrides)`),
			},
		},
	})

	if gets := stub.getRecords(); len(gets) != 0 {
		t.Errorf("invalid configuration reached the create preflight for workspaces %v", gets)
	}
	if patches := stub.patchRecords(); len(patches) != 0 {
		t.Errorf("invalid configuration sent PATCH requests: %#v", patches)
	}
}

func TestStubProviderRoutingConfigRejectsUnsupportedOverrideResolvedDuringApplyBeforePatch(t *testing.T) {
	prepareOfflineRoutingTest(t)
	srv, stub := newProviderRoutingConfigStub(t)
	config := routingStubProviderBlock(srv.URL) + fmt.Sprintf(`
variable "override_field" {
  type    = string
  default = "provider.unsupported"
}

resource "terraform_data" "override" {
  input = var.override_field
}

resource "openrouter_workspace_routing_config" "test" {
  workspace_id = %q
  request_overrides = {
    default_action = "ignore"
    fields = {
      (terraform_data.override.output) = "reject"
    }
  }
}
`, stubRoutingWorkspaceID)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{{
			Config:      config,
			ExpectError: regexp.MustCompile(`Invalid Attribute Value Match|Unsupported routing override field`),
		}},
	})

	if patches := stub.patchRecords(); len(patches) != 0 {
		t.Fatalf("unsupported override resolved during apply sent PATCH requests: %#v", patches)
	}
}

func TestStubProviderRoutingConfigRejectsInvalidRoutesAndEmptyModels(t *testing.T) {
	tests := map[string]struct {
		sections string
		errorRE  string
	}{
		"mixed single and split": {
			sections: `  default = [{
    provider = "anthropic"
    type     = "public"
    split = [
      { provider = "anthropic", type = "byok", share = 50 },
      { provider = "amazon-bedrock", type = "byok", share = 50 },
    ]
  }]
`,
			errorRE: `(?is)invalid provider routing entry.*set provider and type.*or set split`,
		},
		"all route fields omitted": {
			sections: `  default = [{}]
`,
			errorRE: `(?is)invalid provider routing entry.*set provider and type.*or set split`,
		},
		"duplicate route across split": {
			sections: `  default = [
    { provider = "anthropic", type = "public" },
    { split = [
      { provider = "anthropic", type = "public", share = 50 },
      { provider = "amazon-bedrock", type = "byok", share = 50 },
    ] },
  ]
`,
			errorRE: `(?is)duplicate provider routing entry`,
		},
		"split shares do not total 100": {
			sections: `  models = {
    "model/slug" = {
      entries = [{ split = [
        { provider = "anthropic", type = "byok", share = 60 },
        { provider = "amazon-bedrock", type = "byok", share = 30 },
      ] }]
    }
  }
`,
			errorRE: `(?is)traffic split shares must total 100`,
		},
		"empty models": {
			sections: `  models = {}
`,
			errorRE: `(?is)models.*(at least 1|at least one)`,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			prepareOfflineRoutingTest(t)
			srv, stub := newProviderRoutingConfigStub(t)
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: protoV6ProviderFactories(),
				Steps: []resource.TestStep{{
					Config:      routingResourceConfig(srv.URL, stubRoutingWorkspaceID, tc.sections),
					ExpectError: regexp.MustCompile(tc.errorRE),
				}},
			})

			if gets := stub.getRecords(); len(gets) != 0 {
				t.Errorf("invalid configuration reached the create preflight for workspaces %v", gets)
			}
			if patches := stub.patchRecords(); len(patches) != 0 {
				t.Errorf("invalid configuration sent PATCH requests: %#v", patches)
			}
		})
	}
}

func TestStubProviderRoutingConfigRejectsSlugReplacementWithoutTouchingConfig(t *testing.T) {
	prepareOfflineRoutingTest(t)
	srv, stub := newProviderRoutingConfigStub(t)
	stub.seed(stubRoutingWorkspaceID, map[string]any{"default": routingFullJSONSections()["default"]})
	addr := "openrouter_workspace_routing_config.test"
	valid := routingResourceConfig(srv.URL, stubRoutingWorkspaceID, routingDefaultOnlySections)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config:             valid,
				ResourceName:       addr,
				ImportState:        true,
				ImportStateId:      stubRoutingWorkspaceID,
				ImportStatePersist: true,
			},
			{
				Config:      routingResourceConfig(srv.URL, stubRoutingWorkspaceSlug, routingDefaultOnlySections),
				ExpectError: regexp.MustCompile(`(?is)workspace UUID`),
			},
			{
				Config: valid,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "workspace_id", stubRoutingWorkspaceID),
					resource.TestCheckResourceAttr(addr, "default.0.provider", "anthropic"),
					resource.TestCheckResourceAttr(addr, "default.1.split.1.share", "30"),
				),
			},
			{
				Config: routingStubProviderBlock(srv.URL) + `
removed {
  from = openrouter_workspace_routing_config.test
  lifecycle { destroy = false }
}
`,
			},
		},
	})

	if patches := stub.patchRecords(); len(patches) != 0 {
		t.Fatalf("rejected slug replacement modified the seeded configuration: %#v", patches)
	}
	if deletes := stub.deleteRecords(); len(deletes) != 0 {
		t.Fatalf("rejected slug replacement deleted the seeded configuration: %#v", deletes)
	}
}

func TestStubProviderRoutingConfigResourceRejectsUppercaseWorkspaceID(t *testing.T) {
	prepareOfflineRoutingTest(t)
	srv, stub := newProviderRoutingConfigStub(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{{
			Config:      routingResourceConfig(srv.URL, stubRoutingWorkspaceUpperID, routingDefaultOnlySections),
			ExpectError: regexp.MustCompile(`(?is)workspace UUID`),
		}},
	})

	if gets := stub.getRecords(); len(gets) != 0 {
		t.Errorf("invalid resource reached the API for workspaces %v", gets)
	}
	if patches := stub.patchRecords(); len(patches) != 0 {
		t.Errorf("invalid resource sent PATCH requests: %#v", patches)
	}
}

func TestStubProviderRoutingConfigImportRejectsNonCanonicalWorkspaceIDs(t *testing.T) {
	for name, importID := range map[string]string{
		"slug":           stubRoutingWorkspaceSlug,
		"uppercase UUID": stubRoutingWorkspaceUpperID,
	} {
		t.Run(name, func(t *testing.T) {
			prepareOfflineRoutingTest(t)
			srv, stub := newProviderRoutingConfigStub(t)
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: protoV6ProviderFactories(),
				Steps: []resource.TestStep{{
					Config:        routingResourceConfig(srv.URL, stubRoutingWorkspaceID, routingDefaultOnlySections),
					ResourceName:  "openrouter_workspace_routing_config.test",
					ImportState:   true,
					ImportStateId: importID,
					ExpectError:   regexp.MustCompile(`(?is)workspace UUID`),
				}},
			})

			if gets := stub.getRecords(); len(gets) != 0 {
				t.Errorf("invalid import reached the API for workspaces %v", gets)
			}
			if patches := stub.patchRecords(); len(patches) != 0 {
				t.Errorf("invalid import sent PATCH requests: %#v", patches)
			}
			if deletes := stub.deleteRecords(); len(deletes) != 0 {
				t.Errorf("invalid import sent DELETE requests: %#v", deletes)
			}
		})
	}
}

func TestStubProviderRoutingConfigReplacementRefusesExistingDestinationWithoutDeletingOriginal(t *testing.T) {
	prepareOfflineRoutingTest(t)
	srv, stub := newProviderRoutingConfigStub(t)
	stub.seed(stubRoutingWorkspaceBID, map[string]any{"default": routingFullJSONSections()["default"]})

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: routingResourceConfig(srv.URL, stubRoutingWorkspaceID, routingDefaultOnlySections)},
			{
				Config:      routingResourceConfig(srv.URL, stubRoutingWorkspaceBID, routingDefaultOnlySections),
				ExpectError: regexp.MustCompile(`Provider routing configuration already exists`),
			},
		},
	})

	if patches := stub.patchRecords(); len(patches) != 1 || patches[0].workspaceID != stubRoutingWorkspaceID {
		t.Fatalf("PATCH records = %#v, want only initial create on %q", patches, stubRoutingWorkspaceID)
	}
	if deletes := stub.deleteRecords(); len(deletes) != 1 || deletes[0].workspaceID != stubRoutingWorkspaceID {
		t.Fatalf("DELETE records = %#v, want only final TestCase cleanup on %q", deletes, stubRoutingWorkspaceID)
	}
}

func TestStubProviderRoutingConfigWorkspaceChangeForcesReplacement(t *testing.T) {
	prepareOfflineRoutingTest(t)
	srv, stub := newProviderRoutingConfigStub(t)
	addr := "openrouter_workspace_routing_config.test"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: routingResourceConfig(srv.URL, stubRoutingWorkspaceID, routingDefaultOnlySections)},
			{
				Config: routingResourceConfig(srv.URL, stubRoutingWorkspaceBID, routingDefaultOnlySections),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: resource.TestCheckResourceAttr(addr, "workspace_id", stubRoutingWorkspaceBID),
			},
		},
	})

	patches := stub.patchRecords()
	if len(patches) != 2 || patches[0].workspaceID != stubRoutingWorkspaceID || patches[1].workspaceID != stubRoutingWorkspaceBID {
		t.Fatalf("replacement PATCH workspaces = %#v, want [%q, %q]", patches, stubRoutingWorkspaceID, stubRoutingWorkspaceBID)
	}
	for i, patch := range patches {
		if _, present := patch.body["updated_at"]; present {
			t.Errorf("replacement create PATCH %d sent updated_at: %#v", i, patch.body)
		}
	}
	deletes := stub.deleteRecords()
	if len(deletes) != 2 || deletes[0].workspaceID != stubRoutingWorkspaceID || deletes[1].workspaceID != stubRoutingWorkspaceBID {
		t.Fatalf("replacement/delete workspaces = %#v, want old workspace then final cleanup of new workspace", deletes)
	}
}

func TestStubProviderRoutingConfigRead404RemovesState(t *testing.T) {
	prepareOfflineRoutingTest(t)
	srv, stub := newProviderRoutingConfigStub(t)
	cfg := routingResourceConfig(srv.URL, stubRoutingWorkspaceID, routingDefaultOnlySections)
	addr := "openrouter_workspace_routing_config.test"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: cfg},
			{
				PreConfig:          func() { stub.remove(stubRoutingWorkspaceID) },
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				RefreshPlanChecks: resource.RefreshPlanChecks{PostRefresh: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionCreate),
				}},
			},
		},
	})
}

func TestStubProviderRoutingConfigRead403PreservesState(t *testing.T) {
	prepareOfflineRoutingTest(t)
	srv, stub := newProviderRoutingConfigStub(t)
	cfg := routingResourceConfig(srv.URL, stubRoutingWorkspaceID, routingDefaultOnlySections)
	addr := "openrouter_workspace_routing_config.test"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: cfg},
			{
				PreConfig:    func() { stub.forbidReads(true) },
				RefreshState: true,
				ExpectError:  regexp.MustCompile(`(?is)403.*Only management keys can perform this operation`),
			},
			{
				PreConfig: func() { stub.forbidReads(false) },
				Config:    cfg,
				Check:     resource.TestCheckResourceAttr(addr, "id", stubRoutingConfigID),
			},
		},
	})

	if got := len(stub.patchRecords()); got != 1 {
		t.Fatalf("PATCH count = %d, want only the initial create; forbidden read must not recreate", got)
	}
}

func TestStubProviderRoutingConfigDelete404IsIdempotent(t *testing.T) {
	prepareOfflineRoutingTest(t)
	srv, stub := newProviderRoutingConfigStub(t)
	cfg := routingResourceConfig(srv.URL, stubRoutingWorkspaceID, routingDefaultOnlySections)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: cfg},
			{PreConfig: stub.return404OnDelete, Config: cfg},
		},
	})

	if got := len(stub.deleteRecords()); got != 1 {
		t.Fatalf("DELETE count = %d, want the idempotent destroy request", got)
	}
}

func TestStubProviderRoutingConfigDelete409PreservesStateWithoutRetry(t *testing.T) {
	prepareOfflineRoutingTest(t)
	srv, stub := newProviderRoutingConfigStub(t)
	cfg := routingResourceConfig(srv.URL, stubRoutingWorkspaceID, routingDefaultOnlySections)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: cfg},
			{
				PreConfig:   func() { stub.rejectDeletes(true) },
				Config:      routingStubProviderBlock(srv.URL),
				ExpectError: regexp.MustCompile(`(?is)409.*Routing configuration changed since it was read.*(re-?plan|plan again)`),
			},
			{
				PreConfig: func() { stub.rejectDeletes(false) },
				Config:    cfg,
			},
		},
	})

	if got := len(stub.patchRecords()); got != 1 {
		t.Fatalf("PATCH count = %d, want only initial create; failed delete must preserve state", got)
	}
	if deletes := stub.deleteRecords(); len(deletes) != 2 {
		t.Fatalf("DELETE count = %d, want one rejected request and one final cleanup without retries: %#v", len(deletes), deletes)
	}
}

func TestStubProviderRoutingConfigDataSources(t *testing.T) {
	prepareOfflineRoutingTest(t)
	srv, stub := newProviderRoutingConfigStub(t)
	stub.seed(stubRoutingWorkspaceSlug, routingFullJSONSections())

	config := routingStubProviderBlock(srv.URL) + fmt.Sprintf(`
data "openrouter_workspace_routing_config" "one" {
  workspace_id = %q
}

data "openrouter_workspace_routing_configs" "all" {}
`, stubRoutingWorkspaceSlug)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.openrouter_workspace_routing_config.one", "workspace_id", stubRoutingWorkspaceSlug),
					resource.TestCheckResourceAttr("data.openrouter_workspace_routing_config.one", "id", stubRoutingConfigID),
					resource.TestCheckResourceAttr("data.openrouter_workspace_routing_config.one", "default.1.split.0.share", "70"),
					resource.TestCheckResourceAttr("data.openrouter_workspace_routing_config.one", "default.1.split.1.share", "30"),
					resource.TestCheckResourceAttr("data.openrouter_workspace_routing_config.one", "models.%", "1"),
					resource.TestCheckResourceAttr("data.openrouter_workspace_routing_config.one", "models.model/slug.entries.0.provider", "anthropic"),
					resource.TestCheckResourceAttr("data.openrouter_workspace_routing_config.one", "models.model/slug.entries.1.split.0.share", "70"),
					resource.TestCheckResourceAttr("data.openrouter_workspace_routing_config.one", "request_overrides.default_action", "ignore"),
					resource.TestCheckResourceAttr("data.openrouter_workspace_routing_config.one", "problems.#", "0"),
					resource.TestCheckResourceAttr("data.openrouter_workspace_routing_config.one", "problems_truncated", "false"),
					resource.TestCheckResourceAttr("data.openrouter_workspace_routing_configs.all", "data.#", "1"),
					resource.TestCheckResourceAttr("data.openrouter_workspace_routing_configs.all", "data.0.workspace_id", stubRoutingWorkspaceID),
					resource.TestCheckResourceAttr("data.openrouter_workspace_routing_configs.all", "data.0.default.1.split.0.share", "70"),
					resource.TestCheckResourceAttr("data.openrouter_workspace_routing_configs.all", "data.0.models.%", "1"),
					resource.TestCheckResourceAttr("data.openrouter_workspace_routing_configs.all", "data.0.models.model/slug.entries.1.split.1.share", "30"),
					resource.TestCheckNoResourceAttr("data.openrouter_workspace_routing_configs.all", "data.0.problems"),
				),
			},
		},
	})
}

func TestStubProviderRoutingConfigEmptyCollection(t *testing.T) {
	prepareOfflineRoutingTest(t)
	srv, _ := newProviderRoutingConfigStub(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{{
			Config: routingStubProviderBlock(srv.URL) + `
data "openrouter_workspace_routing_configs" "all" {}
`,
			Check: resource.TestCheckResourceAttr("data.openrouter_workspace_routing_configs.all", "data.#", "0"),
		}},
	})
}

func TestStubProviderRoutingConfigWarningUnionsAndTruncation(t *testing.T) {
	prepareOfflineRoutingTest(t)
	srv, stub := newProviderRoutingConfigStub(t)
	stub.seed(stubRoutingWorkspaceSlug, routingFullJSONSections())
	stub.setProblems(stubRoutingWorkspaceSlug, []any{
		map[string]any{
			"code":  "provider_not_found",
			"list":  map[string]any{"level": "default"},
			"entry": map[string]any{"provider": "legacy-cloud", "type": "public"},
		},
		map[string]any{
			"code":  "endpoint_not_found",
			"list":  map[string]any{"level": "model", "key": "model/slug"},
			"entry": map[string]any{"provider": "private-inference", "type": "onprem"},
		},
		map[string]any{
			"code":  "type_not_supported",
			"list":  map[string]any{"level": "model", "key": "model/slug"},
			"entry": map[string]any{"provider": "anthropic", "type": "byok"},
		},
		map[string]any{
			"code": "model_not_found",
			"list": map[string]any{"level": "model", "key": "retired/model"},
		},
		map[string]any{
			"code":  "model_not_served",
			"list":  map[string]any{"level": "default"},
			"model": "anthropic/claude-3.7-sonnet",
		},
	}, true)
	addr := "data.openrouter_workspace_routing_config.one"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{{
			Config: routingStubProviderBlock(srv.URL) + fmt.Sprintf(`
data "openrouter_workspace_routing_config" "one" {
  workspace_id = %q
}
`, stubRoutingWorkspaceSlug),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(addr, "problems.#", "5"),
				resource.TestCheckResourceAttr(addr, "problems_truncated", "true"),
				resource.TestCheckResourceAttr(addr, "problems.0.code", "provider_not_found"),
				resource.TestCheckResourceAttr(addr, "problems.0.list.level", "default"),
				resource.TestCheckResourceAttr(addr, "problems.0.entry.provider", "legacy-cloud"),
				resource.TestCheckResourceAttr(addr, "problems.1.code", "endpoint_not_found"),
				resource.TestCheckResourceAttr(addr, "problems.1.list.level", "model"),
				resource.TestCheckResourceAttr(addr, "problems.1.list.key", "model/slug"),
				resource.TestCheckResourceAttr(addr, "problems.1.entry.type", "onprem"),
				resource.TestCheckResourceAttr(addr, "problems.2.code", "type_not_supported"),
				resource.TestCheckResourceAttr(addr, "problems.2.entry.type", "byok"),
				resource.TestCheckResourceAttr(addr, "problems.3.code", "model_not_found"),
				resource.TestCheckResourceAttr(addr, "problems.3.list.key", "retired/model"),
				resource.TestCheckResourceAttr(addr, "problems.4.code", "model_not_served"),
				resource.TestCheckResourceAttr(addr, "problems.4.model", "anthropic/claude-3.7-sonnet"),
			),
		}},
	})
}

func TestStubProviderRoutingConfigForbiddenIncludesStatusAndReason(t *testing.T) {
	prepareOfflineRoutingTest(t)
	srv, stub := newProviderRoutingConfigStub(t)
	stub.forbidGets = true

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: routingStubProviderBlock(srv.URL) + fmt.Sprintf(`
data "openrouter_workspace_routing_config" "one" {
  workspace_id = %q
}
`, stubRoutingWorkspaceID),
				ExpectError: regexp.MustCompile(`(?is)403.*Only management keys can perform this operation`),
			},
		},
	})
}

func TestStubProviderRoutingConfigConflictIncludesReasonAndReplan(t *testing.T) {
	prepareOfflineRoutingTest(t)
	srv, stub := newProviderRoutingConfigStub(t)
	initial := routingResourceConfig(srv.URL, stubRoutingWorkspaceID, routingDefaultOnlySections)
	changed := routingResourceConfig(srv.URL, stubRoutingWorkspaceID, `  default = [
    { provider = "amazon-bedrock", type = "byok" },
  ]
`)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: initial},
			{
				PreConfig:   stub.rejectNextPatch,
				Config:      changed,
				ExpectError: regexp.MustCompile(`(?is)409.*Routing configuration changed since it was read.*(re-?plan|plan again)`),
			},
		},
	})
}
