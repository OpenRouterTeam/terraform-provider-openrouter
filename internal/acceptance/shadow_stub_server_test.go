package acceptance

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

const (
	stubShadowWorkspaceID  = "550e8400-e29b-41d4-a716-446655440000"
	stubShadowWorkspaceID2 = "550e8400-e29b-41d4-a716-446655440001"
	stubShadowEndpointID   = "7f1e2d3c-4b5a-4c6d-8e7f-901234567890"
	stubShadowEndpointID2  = "7f1e2d3c-4b5a-4c6d-8e7f-901234567891"
	stubShadowByokKeyID    = "3f2b9c1e-5d6a-4e7b-9c8d-0a1b2c3d4e5f"
	stubShadowKeyHash      = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	stubShadowKeyHash2     = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	stubShadowKeyHashOther = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	stubShadowSourceModel  = "example/source-v1"
	stubShadowSourceModel2 = "example/source-v2"
	stubShadowTargetModel  = "example/target-v1"
	stubShadowCreatedAt    = "2026-10-21T10:30:00.000Z"
)

type shadowRuleRecord struct {
	ID               string  `json:"id"`
	WorkspaceID      string  `json:"workspace_id"`
	SourceModel      string  `json:"source_model"`
	TargetModel      *string `json:"target_model"`
	TargetEndpointID *string `json:"target_endpoint_id"`
	TargetByokKeyID  *string `json:"target_byok_key_id"`
	SamplePercent    *int64  `json:"sample_percent"`
	Enabled          bool    `json:"enabled"`
	CreatedAt        string  `json:"created_at"`
	UpdatedAt        string  `json:"updated_at"`
}

type shadowEndpointTarget struct {
	ID                   string   `json:"id"`
	Model                string   `json:"model"`
	ProviderName         string   `json:"provider_name"`
	IsPrivate            bool     `json:"is_private"`
	IsDraft              bool     `json:"is_draft"`
	Quantization         *string  `json:"quantization"`
	ServiceTier          *string  `json:"service_tier"`
	ProviderRegion       *string  `json:"provider_region"`
	IneligibilityReasons []string `json:"ineligibility_reasons"`
}

type shadowByokKeyTarget struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	AllowedModels []string `json:"allowed_models"`
}

type shadowWorkspaceRecord struct {
	ID               string  `json:"id"`
	Name             string  `json:"name"`
	Slug             string  `json:"slug"`
	ShadowAPIKeyHash *string `json:"shadow_api_key_hash"`
	CreatedAt        string  `json:"created_at"`
	UpdatedAt        string  `json:"updated_at"`
}

type shadowRoutingStub struct {
	mu                sync.Mutex
	rules             map[string]*shadowRuleRecord
	ruleOrder         []string
	nextRuleSeq       int
	updateSeq         int
	workspaces        map[string]*shadowWorkspaceRecord
	privateEndpoints  []shadowEndpointTarget
	publicEndpoints   []shadowEndpointTarget
	byokKeys          []shadowByokKeyTarget
	denyBeta          bool
	denyWorkspaces    bool
	failFirstCreate   bool
	replaceAfterWrite bool
}

func prepareOfflineShadowTest(t *testing.T) {
	t.Helper()
	t.Setenv("OPENROUTER_MANAGEMENT_KEY", "")
}

func strPtr(v string) *string { return &v }

func newShadowRoutingStub(t *testing.T) (*httptest.Server, *shadowRoutingStub) {
	t.Helper()

	s := &shadowRoutingStub{
		rules: map[string]*shadowRuleRecord{},
		workspaces: map[string]*shadowWorkspaceRecord{
			stubShadowWorkspaceID: {
				ID:        stubShadowWorkspaceID,
				Name:      "Shadow Workspace",
				Slug:      "shadow-workspace",
				CreatedAt: stubShadowCreatedAt,
				UpdatedAt: stubShadowCreatedAt,
			},
			stubShadowWorkspaceID2: {
				ID:        stubShadowWorkspaceID2,
				Name:      "Shadow Workspace Two",
				Slug:      "shadow-workspace-two",
				CreatedAt: stubShadowCreatedAt,
				UpdatedAt: stubShadowCreatedAt,
			},
		},
		privateEndpoints: []shadowEndpointTarget{
			{
				ID:                   stubShadowEndpointID,
				Model:                stubShadowSourceModel,
				ProviderName:         "Anthropic",
				IsPrivate:            true,
				IsDraft:              false,
				Quantization:         nil,
				ServiceTier:          nil,
				ProviderRegion:       strPtr("us-east-1"),
				IneligibilityReasons: []string{},
			},
		},
		publicEndpoints: []shadowEndpointTarget{
			{
				ID:                   stubShadowEndpointID2,
				Model:                stubShadowTargetModel,
				ProviderName:         "Anthropic",
				IsPrivate:            false,
				IsDraft:              false,
				Quantization:         strPtr("fp16"),
				ServiceTier:          strPtr("priority"),
				ProviderRegion:       nil,
				IneligibilityReasons: []string{},
			},
		},
		byokKeys: []shadowByokKeyTarget{
			{
				ID:            stubShadowByokKeyID,
				Name:          "Production Anthropic Key",
				AllowedModels: nil,
			},
		},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /routing/shadow-rules/targets", s.handleListTargets)
	mux.HandleFunc("GET /routing/shadow-rules", s.handleListRules)
	mux.HandleFunc("POST /routing/shadow-rules", s.handleCreateRule)
	mux.HandleFunc("GET /routing/shadow-rules/{id}", s.handleGetRule)
	mux.HandleFunc("PATCH /routing/shadow-rules/{id}", s.handleUpdateRule)
	mux.HandleFunc("DELETE /routing/shadow-rules/{id}", s.handleDeleteRule)
	mux.HandleFunc("GET /workspaces/{id}", s.handleGetWorkspace)
	mux.HandleFunc("PATCH /workspaces/{id}", s.handleUpdateWorkspace)

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, s
}

func (s *shadowRoutingStub) setDenyBeta(deny bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.denyBeta = deny
}

func (s *shadowRoutingStub) setDenyWorkspaces(deny bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.denyWorkspaces = deny
}

func (s *shadowRoutingStub) setWorkspaceShadowKey(workspaceID string, keyHash *string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ws, ok := s.workspaces[workspaceID]; ok {
		ws.ShadowAPIKeyHash = keyHash
	}
}

func (s *shadowRoutingStub) workspaceShadowKey(workspaceID string) *string {
	s.mu.Lock()
	defer s.mu.Unlock()
	ws, ok := s.workspaces[workspaceID]
	if !ok || ws.ShadowAPIKeyHash == nil {
		return nil
	}
	v := *ws.ShadowAPIKeyHash
	return &v
}

func (s *shadowRoutingStub) deleteRuleExternally(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.rules, id)
}

func (s *shadowRoutingStub) ruleCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.rules)
}

func writeAPIError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]any{
		"error": map[string]any{
			"code":    status,
			"message": message,
		},
	})
}

func (s *shadowRoutingStub) nextUpdatedAtLocked() string {
	s.updateSeq++
	return fmt.Sprintf("2026-10-21T10:30:%02d.000Z", s.updateSeq)
}

func (s *shadowRoutingStub) handleListRules(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.denyBeta {
		writeAPIError(w, http.StatusForbidden, "Shadow routing is not enabled for this organization")
		return
	}
	wsID := r.URL.Query().Get("workspace_id")
	if wsID == "" {
		writeAPIError(w, http.StatusBadRequest, "workspace_id is required")
		return
	}
	if _, ok := s.workspaces[wsID]; !ok {
		writeAPIError(w, http.StatusNotFound, "Workspace not found")
		return
	}
	out := make([]shadowRuleRecord, 0)
	for _, id := range s.ruleOrder {
		if rule, ok := s.rules[id]; ok && rule.WorkspaceID == wsID {
			out = append(out, *rule)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

func (s *shadowRoutingStub) handleCreateRule(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var req map[string]any
	if err := json.Unmarshal(body, &req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "Invalid JSON")
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.denyBeta {
		writeAPIError(w, http.StatusForbidden, "Shadow routing is not enabled for this organization")
		return
	}

	wsID, _ := req["workspace_id"].(string)
	sourceModel, _ := req["source_model"].(string)
	if wsID == "" || sourceModel == "" {
		writeAPIError(w, http.StatusBadRequest, "workspace_id and source_model are required")
		return
	}
	if _, ok := s.workspaces[wsID]; !ok {
		writeAPIError(w, http.StatusNotFound, "Workspace not found")
		return
	}

	var targetModel *string
	if v, ok := req["target_model"].(string); ok && v != "" {
		targetModel = &v
	}
	var targetEndpointID *string
	if v, ok := req["target_endpoint_id"].(string); ok && v != "" {
		targetEndpointID = &v
	}
	var targetByokKeyID *string
	if v, ok := req["target_byok_key_id"].(string); ok && v != "" {
		targetByokKeyID = &v
	}
	if (targetEndpointID == nil) == (targetByokKeyID == nil) {
		writeAPIError(w, http.StatusBadRequest, "Set exactly one of target_endpoint_id and target_byok_key_id; set the other to null")
		return
	}

	var samplePercent *int64
	if raw, exists := req["sample_percent"]; exists && raw != nil {
		if f, ok := raw.(float64); ok {
			v := int64(f)
			samplePercent = &v
		}
	}

	enabled := true
	if raw, exists := req["enabled"]; exists && raw != nil {
		if b, ok := raw.(bool); ok {
			enabled = b
		}
	}

	s.nextRuleSeq++
	id := fmt.Sprintf("019a3b2c-1d4e-7f60-8a9b-0c1d2e3f%04x", s.nextRuleSeq)
	now := s.nextUpdatedAtLocked()
	rec := &shadowRuleRecord{
		ID:               id,
		WorkspaceID:      wsID,
		SourceModel:      sourceModel,
		TargetModel:      targetModel,
		TargetEndpointID: targetEndpointID,
		TargetByokKeyID:  targetByokKeyID,
		SamplePercent:    samplePercent,
		Enabled:          enabled,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	s.rules[id] = rec
	s.ruleOrder = append(s.ruleOrder, id)
	if s.failFirstCreate && s.nextRuleSeq == 1 {
		writeAPIError(w, http.StatusInternalServerError, "Create response lost")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"data": *rec})
}

func (s *shadowRoutingStub) handleGetRule(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.denyBeta {
		writeAPIError(w, http.StatusForbidden, "Shadow routing is not enabled for this organization")
		return
	}
	rec, ok := s.rules[id]
	if !ok {
		writeAPIError(w, http.StatusNotFound, "Resource not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": *rec})
}

func (s *shadowRoutingStub) handleUpdateRule(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	body, _ := io.ReadAll(r.Body)
	var req map[string]any
	if err := json.Unmarshal(body, &req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "Invalid JSON")
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.denyBeta {
		writeAPIError(w, http.StatusForbidden, "Shadow routing is not enabled for this organization")
		return
	}
	rec, ok := s.rules[id]
	if !ok {
		writeAPIError(w, http.StatusNotFound, "Shadow rule not found")
		return
	}

	if wsID, ok := req["workspace_id"].(string); ok && wsID != rec.WorkspaceID {
		writeAPIError(w, http.StatusBadRequest, "workspace_id cannot be changed")
		return
	}
	if src, ok := req["source_model"].(string); ok && src != rec.SourceModel {
		writeAPIError(w, http.StatusBadRequest, "source_model cannot be changed")
		return
	}

	next := *rec
	if raw, exists := req["target_model"]; exists {
		if raw == nil {
			next.TargetModel = nil
		} else if v, ok := raw.(string); ok {
			next.TargetModel = &v
		}
	}
	if raw, exists := req["target_endpoint_id"]; exists {
		if raw == nil {
			next.TargetEndpointID = nil
		} else if v, ok := raw.(string); ok {
			next.TargetEndpointID = &v
		}
	}
	if raw, exists := req["target_byok_key_id"]; exists {
		if raw == nil {
			next.TargetByokKeyID = nil
		} else if v, ok := raw.(string); ok {
			next.TargetByokKeyID = &v
		}
	}
	if (next.TargetEndpointID == nil) == (next.TargetByokKeyID == nil) {
		writeAPIError(w, http.StatusBadRequest, "Set exactly one of target_endpoint_id and target_byok_key_id; set the other to null")
		return
	}
	if raw, exists := req["sample_percent"]; exists {
		if raw == nil {
			next.SamplePercent = nil
		} else if f, ok := raw.(float64); ok {
			v := int64(f)
			next.SamplePercent = &v
		}
	}
	if raw, exists := req["enabled"]; exists && raw != nil {
		if b, ok := raw.(bool); ok {
			next.Enabled = b
		}
	}
	next.UpdatedAt = s.nextUpdatedAtLocked()
	s.rules[id] = &next
	writeJSON(w, http.StatusOK, map[string]any{"data": next})
}

func (s *shadowRoutingStub) handleDeleteRule(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.denyBeta {
		writeAPIError(w, http.StatusForbidden, "Shadow routing is not enabled for this organization")
		return
	}
	if _, ok := s.rules[id]; !ok {
		writeAPIError(w, http.StatusNotFound, "Resource not found")
		return
	}
	delete(s.rules, id)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

func (s *shadowRoutingStub) handleListTargets(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.denyBeta {
		writeAPIError(w, http.StatusForbidden, "Shadow routing is not enabled for this organization")
		return
	}
	wsID := r.URL.Query().Get("workspace_id")
	model := r.URL.Query().Get("model")
	if wsID == "" {
		writeAPIError(w, http.StatusBadRequest, "workspace_id is required")
		return
	}
	if _, ok := s.workspaces[wsID]; !ok {
		writeAPIError(w, http.StatusNotFound, "Workspace not found")
		return
	}

	endpoints := make([]shadowEndpointTarget, 0, len(s.privateEndpoints)+len(s.publicEndpoints))
	endpoints = append(endpoints, s.privateEndpoints...)
	if model != "" {
		for _, ep := range s.publicEndpoints {
			if ep.Model == model {
				endpoints = append(endpoints, ep)
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"data": map[string]any{
			"endpoints": endpoints,
			"byok_keys": s.byokKeys,
		},
	})
}

func (s *shadowRoutingStub) handleGetWorkspace(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.denyWorkspaces {
		writeAPIError(w, http.StatusForbidden, "Shadow routing is not enabled for this organization")
		return
	}
	ws, ok := s.workspaces[id]
	if !ok {
		writeAPIError(w, http.StatusNotFound, "Workspace not found")
		return
	}
	if s.denyBeta {
		writeJSON(w, http.StatusOK, map[string]any{"data": map[string]string{"id": id, "name": ws.Name, "slug": ws.Slug}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": *ws})
}

func (s *shadowRoutingStub) handleUpdateWorkspace(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	body, _ := io.ReadAll(r.Body)
	var req map[string]any
	if err := json.Unmarshal(body, &req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "Invalid JSON")
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.denyWorkspaces {
		writeAPIError(w, http.StatusForbidden, "Shadow routing is not enabled for this organization")
		return
	}
	ws, ok := s.workspaces[id]
	if !ok {
		writeAPIError(w, http.StatusNotFound, "Workspace not found")
		return
	}

	if raw, exists := req["shadow_api_key_hash"]; exists {
		if s.replaceAfterWrite {
			s.replaceAfterWrite = false
			ws.ShadowAPIKeyHash = strPtr(stubShadowKeyHashOther)
			writeAPIError(w, http.StatusInternalServerError, "Assignment response lost")
			return
		}
		if raw == nil {
			ws.ShadowAPIKeyHash = nil
		} else if v, ok := raw.(string); ok {
			ws.ShadowAPIKeyHash = &v
		}
	}
	ws.UpdatedAt = s.nextUpdatedAtLocked()
	writeJSON(w, http.StatusOK, map[string]any{"data": *ws})
}

func shadowStubProviderConfig(serverURL string) string {
	return fmt.Sprintf(`
provider "openrouter" {
  api_key    = "sk-or-mgmt-stub"
  server_url = %q
}
`, serverURL)
}
