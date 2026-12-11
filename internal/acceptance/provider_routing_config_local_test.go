package acceptance

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// TestLocalProviderRoutingConfig exercises the real management API on a
// disposable local workspace. Separate environment variables keep this test
// out of the live suite and keep the live suite's sweeper out of this test.
func TestLocalProviderRoutingConfig(t *testing.T) {
	base := os.Getenv("OPENROUTER_LOCAL_ROUTING_API_URL")
	if base == "" {
		t.Skip("set OPENROUTER_LOCAL_ROUTING_API_URL to run against the local management API")
	}
	endpoint, err := url.Parse(base)
	if err != nil || !localRoutingURL(endpoint) {
		t.Fatal("OPENROUTER_LOCAL_ROUTING_API_URL must be an HTTP loopback URL with no credentials, query, or fragment")
	}
	base = strings.TrimRight(base, "/")
	workspace := os.Getenv("OPENROUTER_LOCAL_ROUTING_WORKSPACE_ID")
	if !regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`).MatchString(workspace) {
		t.Fatal("set OPENROUTER_LOCAL_ROUTING_WORKSPACE_ID to the UUID of a disposable, entitled local workspace")
	}
	key := os.Getenv("OPENROUTER_LOCAL_ROUTING_MANAGEMENT_KEY")
	if key == "" {
		t.Fatal("set OPENROUTER_LOCAL_ROUTING_MANAGEMENT_KEY to a local management key")
	}
	if os.Getenv("TF_LOG") != "" || os.Getenv("TF_LOG_PROVIDER") != "" {
		t.Fatal("unset TF_LOG and TF_LOG_PROVIDER before running with a management key")
	}

	status := func(path string, expected int) error {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+key)
		client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		if resp.StatusCode != expected {
			return fmt.Errorf("GET %s returned HTTP %d, expected %d", path, resp.StatusCode, expected)
		}
		return nil
	}
	collection := "/routing/provider-configs"
	item := collection + "/" + workspace
	if err := status(collection, http.StatusOK); err != nil {
		t.Fatalf("local routing API preflight: %v", err)
	}
	if err := status(item, http.StatusNotFound); err != nil {
		t.Fatalf("refusing to test with a workspace that has a config or cannot be read: %v", err)
	}

	const addr = "openrouter_workspace_routing_config.test"
	config := func(sections, reads string) string {
		return fmt.Sprintf(`
provider "openrouter" {
  server_url = %q
}
resource "openrouter_workspace_routing_config" "test" {
  workspace_id = %q
%s
}
%s`, base, workspace, sections, reads)
	}
	const single = `  default = [{ provider = "anthropic", type = "public" }]`
	model := os.Getenv("OPENROUTER_LOCAL_ROUTING_MODEL")
	if model == "" {
		model = "anthropic/claude-sonnet-5.5-20260928"
	}
	modelProvider := os.Getenv("OPENROUTER_LOCAL_ROUTING_MODEL_PROVIDER")
	if modelProvider == "" {
		modelProvider = "anthropic"
	}
	split := fmt.Sprintf(`  default = [{ split = [
    { provider = "anthropic", type = "public", share = 70 },
    { provider = "amazon-bedrock", type = "public", share = 30 },
  ] }]
  models = {
    %q = { entries = [{ provider = %q, type = "public" }] }
  }
  request_overrides = { default_action = "ignore", fields = { "provider.order" = "reject" } }`, model, modelProvider)
	const reads = `
data "openrouter_workspace_routing_config" "one" {
  workspace_id = openrouter_workspace_routing_config.test.workspace_id
  depends_on   = [openrouter_workspace_routing_config.test]
}
data "openrouter_workspace_routing_configs" "all" {
  depends_on = [openrouter_workspace_routing_config.test]
}
output "workspace_listed" {
  value = contains(data.openrouter_workspace_routing_configs.all.data[*].workspace_id, openrouter_workspace_routing_config.test.workspace_id)
}`
	t.Setenv("OPENROUTER_MANAGEMENT_KEY", key)
	t.Setenv("TF_ACC", "1") // TestMain has already run; no local sweep is needed.
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		CheckDestroy:             func(*terraform.State) error { return status(item, http.StatusNotFound) },
		Steps: []resource.TestStep{
			{Config: config(single, ""), Check: resource.TestCheckResourceAttr(addr, "default.0.type", "public")},
			{
				Config: config(split, reads),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "default.0.split.0.share", "70"),
					resource.TestCheckResourceAttr(addr, "models."+model+".entries.0.provider", modelProvider),
					resource.TestCheckResourceAttrPair(addr, "id", "data.openrouter_workspace_routing_config.one", "id"),
					resource.TestCheckOutput("workspace_listed", "true"),
				),
			},
			{ResourceName: addr, ImportState: true, ImportStateId: workspace, ImportStateVerify: true},
			{
				Config: config(single, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "default.0.provider", "anthropic"),
					resource.TestCheckResourceAttr(addr, "models.%", "0"),
					resource.TestCheckNoResourceAttr(addr, "request_overrides.default_action"),
				),
			},
		},
	})
}

func localRoutingURL(endpoint *url.URL) bool {
	if endpoint.Scheme != "http" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" {
		return false
	}
	host := endpoint.Hostname()
	return host == "localhost" || net.ParseIP(host).IsLoopback()
}
