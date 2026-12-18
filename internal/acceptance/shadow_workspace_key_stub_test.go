package acceptance

import (
	"fmt"
	"net/http"
	"os"
	"regexp"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func TestStubWorkspaceShadowKeyExampleRotation(t *testing.T) {
	prepareOfflineShadowTest(t)
	server, stub := newShadowRoutingStub(t)
	example, err := os.ReadFile("../../examples/resources/openrouter_workspace_shadow_key/resource.tf")
	if err != nil {
		t.Fatal(err)
	}
	config := shadowStubProviderConfig(server.URL) + string(example)
	mux := server.Config.Handler.(*http.ServeMux)
	var created atomic.Int32
	key := func(hash string) map[string]string {
		return map[string]string{"hash": hash, "name": "Shadow traffic", "workspace_id": stubShadowWorkspaceID, "created_at": stubShadowCreatedAt}
	}
	mux.HandleFunc("POST /keys", func(writer http.ResponseWriter, request *http.Request) {
		hash := stubShadowKeyHash
		if created.Add(1) > 1 {
			hash = stubShadowKeyHash2
		}
		writeJSON(writer, http.StatusCreated, map[string]any{"data": key(hash), "key": "example"})
	})
	mux.HandleFunc("/keys/{hash}", func(writer http.ResponseWriter, request *http.Request) {
		hash := request.PathValue("hash")
		if request.Method == http.MethodDelete {
			current := stub.workspaceShadowKey(stubShadowWorkspaceID)
			if hash == stubShadowKeyHash && (current == nil || *current != stubShadowKeyHash2) {
				t.Error("old key deleted before the workspace switched to its replacement")
			}
			writeJSON(writer, http.StatusOK, map[string]bool{"deleted": true})
			return
		}
		writeJSON(writer, http.StatusOK, map[string]any{"data": key(hash)})
	})
	const address = "openrouter_workspace_shadow_key.example"
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: config, Check: resource.TestCheckResourceAttr(address, "key_hash", stubShadowKeyHash)},
			{Config: config, Taint: []string{"openrouter_api_key.shadow"}, Check: resource.TestCheckResourceAttr(address, "key_hash", stubShadowKeyHash2)},
		},
	})
}

func TestStubWorkspaceShadowKeyLifecycleImportAndDestroy(t *testing.T) {
	prepareOfflineShadowTest(t)
	srv, stub := newShadowRoutingStub(t)
	addr := "openrouter_workspace_shadow_key.test"

	cfg1 := shadowStubProviderConfig(srv.URL) + fmt.Sprintf(`
resource "openrouter_workspace_shadow_key" "test" {
  workspace_id = %q
  key_hash     = %q
}
`, stubShadowWorkspaceID, stubShadowKeyHash)

	cfg2 := shadowStubProviderConfig(srv.URL) + fmt.Sprintf(`
resource "openrouter_workspace_shadow_key" "test" {
  workspace_id = %q
  key_hash     = %q
}
`, stubShadowWorkspaceID, stubShadowKeyHash2)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: cfg1,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "workspace_id", stubShadowWorkspaceID),
					resource.TestCheckResourceAttr(addr, "key_hash", stubShadowKeyHash),
				),
			},
			{
				ResourceName:                         addr,
				ImportState:                          true,
				ImportStateId:                        stubShadowWorkspaceID,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "workspace_id",
			},
			{
				Config:             cfg1,
				PlanOnly:           true,
				ExpectNonEmptyPlan: false,
			},
			{
				Config: cfg2,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "workspace_id", stubShadowWorkspaceID),
					resource.TestCheckResourceAttr(addr, "key_hash", stubShadowKeyHash2),
				),
			},
		},
	})

	if got := stub.workspaceShadowKey(stubShadowWorkspaceID); got != nil {
		t.Fatalf("expected destroy to clear workspace shadow_api_key_hash to null, got %q", *got)
	}
}

func TestStubWorkspaceShadowKeyDoesNotRetryOverAnotherAssignment(t *testing.T) {
	prepareOfflineShadowTest(t)
	server, stub := newShadowRoutingStub(t)
	stub.replaceAfterWrite = true
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{{
			Config: shadowStubProviderConfig(server.URL) + fmt.Sprintf(`
resource "openrouter_workspace_shadow_key" "test" {
  workspace_id = %q
  key_hash     = %q
}
`, stubShadowWorkspaceID, stubShadowKeyHash),
			ExpectError: regexp.MustCompile(`Assignment response lost`),
		}},
	})
	if current := stub.workspaceShadowKey(stubShadowWorkspaceID); current == nil || *current != stubShadowKeyHashOther {
		t.Fatal("expected the other assignment to survive a failed write")
	}
}

func TestStubWorkspaceShadowKeyRefusesOverwriteForeignBinding(t *testing.T) {
	prepareOfflineShadowTest(t)
	srv, stub := newShadowRoutingStub(t)
	stub.setWorkspaceShadowKey(stubShadowWorkspaceID, strPtr(stubShadowKeyHashOther))

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: shadowStubProviderConfig(srv.URL) + fmt.Sprintf(`
resource "openrouter_workspace_shadow_key" "test" {
  workspace_id = %q
  key_hash     = %q
}
`, stubShadowWorkspaceID, stubShadowKeyHash),
				ExpectError: regexp.MustCompile(`Workspace already has a shadow key`),
			},
		},
	})

	got := stub.workspaceShadowKey(stubShadowWorkspaceID)
	if got == nil || *got != stubShadowKeyHashOther {
		t.Fatalf("expected foreign shadow_api_key_hash %q to remain untouched, got %v", stubShadowKeyHashOther, got)
	}
}

func TestStubWorkspaceShadowKeyReplacementChecksDestinationBeforeDestroy(t *testing.T) {
	prepareOfflineShadowTest(t)
	server, stub := newShadowRoutingStub(t)
	stub.setWorkspaceShadowKey(stubShadowWorkspaceID2, strPtr(stubShadowKeyHashOther))
	config := func(workspaceID, hash string) string {
		return shadowStubProviderConfig(server.URL) + fmt.Sprintf(`
resource "openrouter_workspace_shadow_key" "test" {
  workspace_id = %q
  key_hash     = %q
}
`, workspaceID, hash)
	}
	source := config(stubShadowWorkspaceID, stubShadowKeyHash)
	destination := config(stubShadowWorkspaceID2, stubShadowKeyHash2)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: source},
			{
				Config:      destination,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Workspace already has a shadow key`),
			},
			{
				Config:      config("550e8400-e29b-41d4-a716-446655440002", stubShadowKeyHash2),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Destination workspace not found`),
			},
			{
				PreConfig: func() {
					if current := stub.workspaceShadowKey(stubShadowWorkspaceID); current == nil || *current != stubShadowKeyHash {
						t.Fatal("failed replacement cleared the source assignment")
					}
					if current := stub.workspaceShadowKey(stubShadowWorkspaceID2); current == nil || *current != stubShadowKeyHashOther {
						t.Fatal("failed replacement changed the destination assignment")
					}
				},
				Config:   source,
				PlanOnly: true,
			},
			{
				PreConfig: func() { stub.setWorkspaceShadowKey(stubShadowWorkspaceID2, nil) },
				Config:    destination,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("openrouter_workspace_shadow_key.test", "workspace_id", stubShadowWorkspaceID2),
					resource.TestCheckResourceAttr("openrouter_workspace_shadow_key.test", "key_hash", stubShadowKeyHash2),
				),
			},
		},
	})
	if stub.workspaceShadowKey(stubShadowWorkspaceID) != nil {
		t.Fatal("successful replacement left the source key assigned")
	}
}

func TestStubWorkspaceShadowKeyRefusesDeleteForeignBinding(t *testing.T) {
	prepareOfflineShadowTest(t)
	srv, stub := newShadowRoutingStub(t)

	cfgWithResource := shadowStubProviderConfig(srv.URL) + fmt.Sprintf(`
resource "openrouter_workspace_shadow_key" "test" {
  workspace_id = %q
  key_hash     = %q
}
`, stubShadowWorkspaceID, stubShadowKeyHash)

	cfgEmpty := shadowStubProviderConfig(srv.URL)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: cfgWithResource,
				Check:  resource.TestCheckResourceAttr("openrouter_workspace_shadow_key.test", "key_hash", stubShadowKeyHash),
			},
			{
				// Mutate workspace out-of-band to a foreign key hash, then attempt destroy.
				PreConfig: func() {
					stub.setWorkspaceShadowKey(stubShadowWorkspaceID, strPtr(stubShadowKeyHashOther))
				},
				Config:      cfgEmpty,
				ExpectError: regexp.MustCompile(`Workspace shadow key changed outside Terraform`),
			},
			{
				// Verify foreign key was not cleared, then restore owned key so test teardown destroy succeeds.
				PreConfig: func() {
					got := stub.workspaceShadowKey(stubShadowWorkspaceID)
					if got == nil || *got != stubShadowKeyHashOther {
						t.Errorf("expected foreign shadow_api_key_hash %q to survive failed destroy, got %v", stubShadowKeyHashOther, got)
					}
					stub.setWorkspaceShadowKey(stubShadowWorkspaceID, strPtr(stubShadowKeyHash))
				},
				Config: cfgEmpty,
			},
		},
	})
}

func TestStubWorkspaceShadowKeyBeta403KeepsState(t *testing.T) {
	prepareOfflineShadowTest(t)
	srv, stub := newShadowRoutingStub(t)

	cfg := shadowStubProviderConfig(srv.URL) + fmt.Sprintf(`
resource "openrouter_workspace_shadow_key" "test" {
  workspace_id = %q
  key_hash     = %q
}
`, stubShadowWorkspaceID, stubShadowKeyHash)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: cfg,
				Check:  resource.TestCheckResourceAttr("openrouter_workspace_shadow_key.test", "key_hash", stubShadowKeyHash),
			},
			{
				PreConfig: func() {
					stub.setDenyWorkspaces(true)
				},
				Config:      cfg,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`HTTP 403`),
			},
			{
				PreConfig: func() {
					stub.setDenyWorkspaces(false)
					stub.setDenyBeta(true)
				},
				Config:      cfg,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Workspace shadow key is not visible`),
			},
			{
				PreConfig:          func() { stub.setDenyBeta(false) },
				Config:             cfg,
				PlanOnly:           true,
				ExpectNonEmptyPlan: false,
			},
		},
	})
}
