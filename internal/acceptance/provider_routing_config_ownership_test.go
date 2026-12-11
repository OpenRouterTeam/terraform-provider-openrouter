package acceptance

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func TestStubProviderRoutingConfigPreservesOverridesDuringHandoff(t *testing.T) {
	prepareOfflineRoutingTest(t)
	srv, stub := newProviderRoutingConfigStub(t)
	const config = "openrouter_workspace_routing_config.test"
	const handoff = `  default = [{ provider = "openai", type = "public" }]
  lifecycle { ignore_changes = [request_overrides] }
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
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: routingResourceConfig(srv.URL, stubRoutingWorkspaceID, routingDefaultAndOverridesSections)},
			{
				Config: routingResourceConfig(srv.URL, stubRoutingWorkspaceID, handoff),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(config, "default.0.provider", "openai"),
					resource.TestCheckResourceAttr(config, "request_overrides.fields.provider.order", "reject"),
				),
			},
			{
				Config: routingStubProviderBlock(srv.URL) + forget,
				Check:  resource.TestCheckResourceAttr("data.openrouter_workspace_routing_config.existing", "request_overrides.fields.provider.order", "reject"),
			},
		},
	})
	patches := stub.patchRecords()
	if len(patches) != 2 {
		t.Fatalf("PATCH count = %d, want 2", len(patches))
	}
	if _, sent := patches[1].body["request_overrides"]; sent {
		t.Fatal("the update sent request_overrides despite ignore_changes")
	}
	if len(stub.deleteRecords()) != 0 {
		t.Fatal("relinquishing Terraform ownership deleted the routing configuration")
	}
}
