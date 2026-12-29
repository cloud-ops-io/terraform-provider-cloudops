package provider

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/cloud-ops-io/terraform-provider-cloudops/internal/fake"
)

// The right-hand side is what the platform's own mask_webhook_url answers.
func TestAlertWebhookMask(t *testing.T) {
	for raw, want := range map[string]string{
		"https://hooks.example.com/T000/B000/secrettoken": "https://hooks.example.com/…oken",
		"https://Hooks.Example.com:8443/a/b?token=xyz12":  "https://hooks.example.com:8443/…yz12",
		"https://a.example":       "https://a.example/…",
		"https://a.example/abc":   "https://a.example/…",
		"https://a.example/abcd":  "https://a.example/…abcd",
		"https://a.example/é€xyz": "https://a.example/…€xyz",
	} {
		if got := alertWebhookMask(raw); got != want {
			t.Errorf("mask of %q = %q, want %q", raw, got, want)
		}
		if got := alertWebhookState(types.StringValue(raw), want); got.ValueString() != raw {
			t.Errorf("%q was not kept: %q", raw, got.ValueString())
		}
	}
	if got := alertWebhookState(types.StringValue("https://a.example/1111"), "https://a.example/…2222"); got.ValueString() != "https://a.example/…2222" {
		t.Errorf("a changed webhook was not noticed: %q", got.ValueString())
	}
}

// One rule through create, a new webhook, and a webhook changed elsewhere.
func TestAccMonitoringAlertRuleWebhookChange(t *testing.T) {
	srv := fake.New()
	defer srv.Close()
	monitoringRegisterAlertRules(srv)
	const name = "cloudops_alert_rule.hook"
	config := func(url string) string {
		return srv.ProviderConfig() + fmt.Sprintf(`
resource "cloudops_alert_rule" "hook" {
  name        = "hook"
  alert_type  = "disk_usage"
  threshold   = 80
  webhook_url = %q
}
`, url)
	}
	const first, second = "https://hooks.example.com/T0/first", "https://hooks.example.com/T0/other"
	var id string
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config(first), Check: func(s *terraform.State) error {
				id = s.RootModule().Resources[name].Primary.ID
				return nil
			}},
			{Config: config(second), Check: resource.TestCheckResourceAttr(name, "webhook_url", second)},
			{
				PreConfig: func() {
					item := srv.Get("/api/alerts/rules", id)
					item["webhook_url"] = alertWebhookMask("https://elsewhere.example.com/T9/zzzz")
					srv.Seed("/api/alerts/rules", item)
				},
				Config: config(second),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(name, plancheck.ResourceActionUpdate),
				}},
				Check: func(*terraform.State) error {
					if got := srv.Get("/api/alerts/rules", id)["webhook_url"]; got != alertWebhookMask(second) {
						return fmt.Errorf("the webhook was not put back: %v", got)
					}
					return nil
				},
			},
		},
	})
}
