package acceptance

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func TestStubProviderRoutingConfigClearsDefaultAndPreservesIgnoredOverrides(t *testing.T) {
	prepareOfflineRoutingTest(t)
	srv, stub := newProviderRoutingConfigStub(t)
	const config = "openrouter_workspace_routing_config.test"
	const overridesOnly = `  lifecycle { ignore_changes = [request_overrides] }
`
	const forget = `
removed {
  from = openrouter_workspace_routing_config.test
  lifecycle { destroy = false }
}
data "openrouter_workspace_routing_config" "existing" {
  workspace_id = "` + stubRoutingWorkspaceID + `"
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: routingResourceConfig(srv.URL, stubRoutingWorkspaceID, routingDefaultAndOverridesSections)},
			{
				Config: routingResourceConfig(srv.URL, stubRoutingWorkspaceID, overridesOnly),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(config, "default.#", "0"),
					resource.TestCheckResourceAttr(config, "request_overrides.fields.provider.order", "reject"),
				),
			},
			{
				Config:   routingResourceConfig(srv.URL, stubRoutingWorkspaceID, overridesOnly),
				PlanOnly: true,
			},
			{
				Config: routingStubProviderBlock(srv.URL) + forget,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.openrouter_workspace_routing_config.existing", "default.#", "0"),
					resource.TestCheckResourceAttr("data.openrouter_workspace_routing_config.existing", "request_overrides.fields.provider.order", "reject"),
				),
			},
		},
	})
	patches := stub.patchRecords()
	if len(patches) != 2 {
		t.Fatalf("PATCH count = %d, want 2", len(patches))
	}
	if value, sent := patches[1].body["default"]; !sent || value != nil {
		t.Fatalf("update default = %#v (sent %t), want explicit null", value, sent)
	}
	if _, sent := patches[1].body["request_overrides"]; sent {
		t.Fatal("the update sent request_overrides despite ignore_changes")
	}
	if len(stub.deleteRecords()) != 0 {
		t.Fatal("relinquishing Terraform ownership deleted the routing configuration")
	}
}

func TestStubProviderRoutingConfigRejectsClearingLastManagedSection(t *testing.T) {
	prepareOfflineRoutingTest(t)
	srv, stub := newProviderRoutingConfigStub(t)
	const forget = `
removed {
  from = openrouter_workspace_routing_config.test
  lifecycle { destroy = false }
}
data "openrouter_workspace_routing_config" "existing" {
  workspace_id = "` + stubRoutingWorkspaceID + `"
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: routingResourceConfig(srv.URL, stubRoutingWorkspaceID, routingDefaultOnlySections)},
			{
				Config:      routingResourceConfig(srv.URL, stubRoutingWorkspaceID, ""),
				ExpectError: regexp.MustCompile(`(?is)at least one.*(default|models|request_overrides)`),
			},
			{
				Config: routingStubProviderBlock(srv.URL) + forget,
				Check:  resource.TestCheckResourceAttr("data.openrouter_workspace_routing_config.existing", "default.0.provider", "anthropic"),
			},
		},
	})
	if patches := stub.patchRecords(); len(patches) != 1 {
		t.Fatalf("rejected update sent PATCH requests: %#v", patches)
	}
	if len(stub.deleteRecords()) != 0 {
		t.Fatal("relinquishing Terraform ownership deleted the routing configuration")
	}
}
