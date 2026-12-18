package acceptance

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func TestStubShadowRuleLifecycleImportUpdateAndReplace(t *testing.T) {
	prepareOfflineShadowTest(t)
	srv, stub := newShadowRoutingStub(t)
	addr := "openrouter_shadow_rule.test"

	var firstID string
	var secondID string

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: shadowStubProviderConfig(srv.URL) + fmt.Sprintf(`
resource "openrouter_shadow_rule" "test" {
  workspace_id       = %q
  source_model       = %q
  target_model       = %q
  target_endpoint_id = %q
  sample_percent     = 25
}
`, stubShadowWorkspaceID, stubShadowSourceModel, stubShadowTargetModel, stubShadowEndpointID),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(addr, "id"),
					resource.TestCheckResourceAttr(addr, "workspace_id", stubShadowWorkspaceID),
					resource.TestCheckResourceAttr(addr, "source_model", stubShadowSourceModel),
					resource.TestCheckResourceAttr(addr, "target_model", stubShadowTargetModel),
					resource.TestCheckResourceAttr(addr, "target_endpoint_id", stubShadowEndpointID),
					resource.TestCheckNoResourceAttr(addr, "target_byok_key_id"),
					resource.TestCheckResourceAttr(addr, "sample_percent", "25"),
					resource.TestCheckResourceAttr(addr, "enabled", "true"),
					resource.TestCheckResourceAttrSet(addr, "created_at"),
					resource.TestCheckResourceAttrSet(addr, "updated_at"),
					func(s *terraform.State) error {
						rs, ok := s.RootModule().Resources[addr]
						if !ok {
							return fmt.Errorf("missing resource %s in state", addr)
						}
						firstID = rs.Primary.ID
						return nil
					},
				),
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				Config: shadowStubProviderConfig(srv.URL) + fmt.Sprintf(`
resource "openrouter_shadow_rule" "test" {
  workspace_id       = %q
  source_model       = %q
  target_model       = %q
  target_endpoint_id = %q
  sample_percent     = 25
}
`, stubShadowWorkspaceID, stubShadowSourceModel, stubShadowTargetModel, stubShadowEndpointID),
				PlanOnly:           true,
				ExpectNonEmptyPlan: false,
			},
			{
				// Switch target from endpoint to BYOK key, clear target_model and sample_percent, disable rule.
				Config: shadowStubProviderConfig(srv.URL) + fmt.Sprintf(`
resource "openrouter_shadow_rule" "test" {
  workspace_id       = %q
  source_model       = %q
  target_byok_key_id = %q
  enabled            = false
}
`, stubShadowWorkspaceID, stubShadowSourceModel, stubShadowByokKeyID),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrWith(addr, "id", func(v string) error {
						if v != firstID {
							return fmt.Errorf("expected in-place update preserving id %q, got %q", firstID, v)
						}
						return nil
					}),
					resource.TestCheckNoResourceAttr(addr, "target_model"),
					resource.TestCheckNoResourceAttr(addr, "target_endpoint_id"),
					resource.TestCheckResourceAttr(addr, "target_byok_key_id", stubShadowByokKeyID),
					resource.TestCheckNoResourceAttr(addr, "sample_percent"),
					resource.TestCheckResourceAttr(addr, "enabled", "false"),
				),
			},
			{
				// Switch back to endpoint target and re-enable with sample_percent = 100.
				Config: shadowStubProviderConfig(srv.URL) + fmt.Sprintf(`
resource "openrouter_shadow_rule" "test" {
  workspace_id       = %q
  source_model       = %q
  target_endpoint_id = %q
  sample_percent     = 100
  enabled            = true
}
`, stubShadowWorkspaceID, stubShadowSourceModel, stubShadowEndpointID),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrWith(addr, "id", func(v string) error {
						if v != firstID {
							return fmt.Errorf("expected in-place update preserving id %q, got %q", firstID, v)
						}
						return nil
					}),
					resource.TestCheckResourceAttr(addr, "target_endpoint_id", stubShadowEndpointID),
					resource.TestCheckNoResourceAttr(addr, "target_byok_key_id"),
					resource.TestCheckResourceAttr(addr, "sample_percent", "100"),
					resource.TestCheckResourceAttr(addr, "enabled", "true"),
				),
			},
			{
				// Changing source_model forces replacement.
				Config: shadowStubProviderConfig(srv.URL) + fmt.Sprintf(`
resource "openrouter_shadow_rule" "test" {
  workspace_id       = %q
  source_model       = %q
  target_endpoint_id = %q
}
`, stubShadowWorkspaceID, stubShadowSourceModel2, stubShadowEndpointID),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "source_model", stubShadowSourceModel2),
					resource.TestCheckResourceAttrWith(addr, "id", func(v string) error {
						if v == firstID {
							return fmt.Errorf("expected replacement on source_model change, still got id %q", v)
						}
						secondID = v
						return nil
					}),
				),
			},
			{
				// Changing workspace_id forces replacement.
				Config: shadowStubProviderConfig(srv.URL) + fmt.Sprintf(`
resource "openrouter_shadow_rule" "test" {
  workspace_id       = %q
  source_model       = %q
  target_endpoint_id = %q
}
`, stubShadowWorkspaceID2, stubShadowSourceModel2, stubShadowEndpointID),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "workspace_id", stubShadowWorkspaceID2),
					resource.TestCheckResourceAttrWith(addr, "id", func(v string) error {
						if v == secondID {
							return fmt.Errorf("expected replacement on workspace_id change, still got id %q", v)
						}
						return nil
					}),
				),
			},
		},
	})

	if got := stub.ruleCount(); got != 0 {
		t.Fatalf("expected all shadow rules destroyed, %d remaining", got)
	}
}

func TestStubShadowRuleDoesNotRetryAmbiguousCreate(t *testing.T) {
	prepareOfflineShadowTest(t)
	server, stub := newShadowRoutingStub(t)
	stub.failFirstCreate = true
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{{
			Config: shadowStubProviderConfig(server.URL) + fmt.Sprintf(`
resource "openrouter_shadow_rule" "test" {
  workspace_id       = %q
  source_model       = %q
  target_endpoint_id = %q
}
`, stubShadowWorkspaceID, stubShadowSourceModel, stubShadowEndpointID),
			ExpectError: regexp.MustCompile(`Create response lost`),
		}},
	})
	if count := stub.ruleCount(); count != 1 {
		t.Fatalf("expected one rule after an ambiguous create, got %d", count)
	}
}

func TestStubShadowRuleExternalDeleteRecreates(t *testing.T) {
	prepareOfflineShadowTest(t)
	srv, stub := newShadowRoutingStub(t)
	addr := "openrouter_shadow_rule.test"

	var originalID string

	cfg := shadowStubProviderConfig(srv.URL) + fmt.Sprintf(`
resource "openrouter_shadow_rule" "test" {
  workspace_id       = %q
  source_model       = %q
  target_endpoint_id = %q
}
`, stubShadowWorkspaceID, stubShadowSourceModel, stubShadowEndpointID)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: cfg,
				Check: func(s *terraform.State) error {
					rs, ok := s.RootModule().Resources[addr]
					if !ok {
						return fmt.Errorf("missing resource %s in state", addr)
					}
					originalID = rs.Primary.ID
					return nil
				},
			},
			{
				PreConfig: func() {
					stub.deleteRuleExternally(originalID)
				},
				Config: cfg,
				Check: resource.TestCheckResourceAttrWith(addr, "id", func(v string) error {
					if v == originalID {
						return fmt.Errorf("expected recreated rule with new id after external delete, still got %q", v)
					}
					return nil
				}),
			},
		},
	})
}

func TestStubShadowRuleBeta403KeepsState(t *testing.T) {
	prepareOfflineShadowTest(t)
	srv, stub := newShadowRoutingStub(t)
	addr := "openrouter_shadow_rule.test"

	cfg := shadowStubProviderConfig(srv.URL) + fmt.Sprintf(`
resource "openrouter_shadow_rule" "test" {
  workspace_id       = %q
  source_model       = %q
  target_endpoint_id = %q
}
`, stubShadowWorkspaceID, stubShadowSourceModel, stubShadowEndpointID)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: cfg,
				Check:  resource.TestCheckResourceAttrSet(addr, "id"),
			},
			{
				PreConfig: func() {
					stub.setDenyBeta(true)
				},
				Config:      cfg,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`(?i)403|forbidden|not enabled`),
			},
			{
				PreConfig: func() {
					stub.setDenyBeta(false)
				},
				Config:             cfg,
				PlanOnly:           true,
				ExpectNonEmptyPlan: false,
			},
		},
	})
}

func TestStubShadowRuleTargetValidation(t *testing.T) {
	prepareOfflineShadowTest(t)
	srv, _ := newShadowRoutingStub(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: shadowStubProviderConfig(srv.URL) + fmt.Sprintf(`
resource "openrouter_shadow_rule" "both" {
  workspace_id       = %q
  source_model       = %q
  target_endpoint_id = %q
  target_byok_key_id = %q
}
`, stubShadowWorkspaceID, stubShadowSourceModel, stubShadowEndpointID, stubShadowByokKeyID),
				ExpectError: regexp.MustCompile(`(?i)target_endpoint_id|target_byok_key_id|exactly one|conflict`),
			},
			{
				Config: shadowStubProviderConfig(srv.URL) + fmt.Sprintf(`
resource "openrouter_shadow_rule" "neither" {
  workspace_id = %q
  source_model = %q
}
`, stubShadowWorkspaceID, stubShadowSourceModel),
				ExpectError: regexp.MustCompile(`(?i)target_endpoint_id|target_byok_key_id|exactly one|at least one`),
			},
		},
	})
}

func TestStubShadowRuleDataSources(t *testing.T) {
	prepareOfflineShadowTest(t)
	srv, _ := newShadowRoutingStub(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: shadowStubProviderConfig(srv.URL) + fmt.Sprintf(`
resource "openrouter_shadow_rule" "test" {
  workspace_id       = %q
  source_model       = %q
  target_model       = %q
  target_endpoint_id = %q
  sample_percent     = 15
}

data "openrouter_shadow_rule" "single" {
  id = openrouter_shadow_rule.test.id
}

data "openrouter_shadow_rules" "all" {
  workspace_id = openrouter_shadow_rule.test.workspace_id
}

data "openrouter_shadow_rule_targets" "private_only" {
  workspace_id = %q
}

data "openrouter_shadow_rule_targets" "with_model" {
  workspace_id = %q
  model        = %q
}
`, stubShadowWorkspaceID, stubShadowSourceModel, stubShadowTargetModel, stubShadowEndpointID,
					stubShadowWorkspaceID, stubShadowWorkspaceID, stubShadowTargetModel),
				Check: resource.ComposeAggregateTestCheckFunc(
					// data.openrouter_shadow_rule
					resource.TestCheckResourceAttrPair("data.openrouter_shadow_rule.single", "id", "openrouter_shadow_rule.test", "id"),
					resource.TestCheckResourceAttr("data.openrouter_shadow_rule.single", "workspace_id", stubShadowWorkspaceID),
					resource.TestCheckResourceAttr("data.openrouter_shadow_rule.single", "source_model", stubShadowSourceModel),
					resource.TestCheckResourceAttr("data.openrouter_shadow_rule.single", "target_model", stubShadowTargetModel),
					resource.TestCheckResourceAttr("data.openrouter_shadow_rule.single", "target_endpoint_id", stubShadowEndpointID),
					resource.TestCheckResourceAttr("data.openrouter_shadow_rule.single", "sample_percent", "15"),
					resource.TestCheckResourceAttr("data.openrouter_shadow_rule.single", "enabled", "true"),
					resource.TestCheckResourceAttrSet("data.openrouter_shadow_rule.single", "created_at"),
					resource.TestCheckResourceAttrSet("data.openrouter_shadow_rule.single", "updated_at"),

					// data.openrouter_shadow_rules
					resource.TestCheckResourceAttr("data.openrouter_shadow_rules.all", "rules.#", "1"),
					resource.TestCheckResourceAttrPair("data.openrouter_shadow_rules.all", "rules.0.id", "openrouter_shadow_rule.test", "id"),
					resource.TestCheckResourceAttr("data.openrouter_shadow_rules.all", "rules.0.source_model", stubShadowSourceModel),
					resource.TestCheckResourceAttr("data.openrouter_shadow_rules.all", "rules.0.sample_percent", "15"),

					// data.openrouter_shadow_rule_targets (without model: private endpoint + byok key)
					resource.TestCheckResourceAttr("data.openrouter_shadow_rule_targets.private_only", "endpoints.#", "1"),
					resource.TestCheckResourceAttr("data.openrouter_shadow_rule_targets.private_only", "endpoints.0.id", stubShadowEndpointID),
					resource.TestCheckResourceAttr("data.openrouter_shadow_rule_targets.private_only", "endpoints.0.model", stubShadowSourceModel),
					resource.TestCheckResourceAttr("data.openrouter_shadow_rule_targets.private_only", "endpoints.0.provider_name", "Anthropic"),
					resource.TestCheckResourceAttr("data.openrouter_shadow_rule_targets.private_only", "endpoints.0.is_private", "true"),
					resource.TestCheckResourceAttr("data.openrouter_shadow_rule_targets.private_only", "endpoints.0.is_draft", "false"),
					resource.TestCheckResourceAttr("data.openrouter_shadow_rule_targets.private_only", "endpoints.0.provider_region", "us-east-1"),
					resource.TestCheckResourceAttr("data.openrouter_shadow_rule_targets.private_only", "endpoints.0.ineligibility_reasons.#", "0"),
					resource.TestCheckResourceAttr("data.openrouter_shadow_rule_targets.private_only", "byok_keys.#", "1"),
					resource.TestCheckResourceAttr("data.openrouter_shadow_rule_targets.private_only", "byok_keys.0.id", stubShadowByokKeyID),
					resource.TestCheckResourceAttr("data.openrouter_shadow_rule_targets.private_only", "byok_keys.0.name", "Production Anthropic Key"),

					// data.openrouter_shadow_rule_targets (with model: includes public endpoint too)
					resource.TestCheckResourceAttr("data.openrouter_shadow_rule_targets.with_model", "endpoints.#", "2"),
					resource.TestCheckResourceAttr("data.openrouter_shadow_rule_targets.with_model", "endpoints.1.id", stubShadowEndpointID2),
					resource.TestCheckResourceAttr("data.openrouter_shadow_rule_targets.with_model", "endpoints.1.is_private", "false"),
					resource.TestCheckResourceAttr("data.openrouter_shadow_rule_targets.with_model", "endpoints.1.quantization", "fp16"),
					resource.TestCheckResourceAttr("data.openrouter_shadow_rule_targets.with_model", "endpoints.1.service_tier", "priority"),
				),
			},
		},
	})
}
