package provider

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/cloud-ops-io/terraform-provider-cloudops/internal/client"
	"github.com/cloud-ops-io/terraform-provider-cloudops/internal/fake"
)

func init() { lbQuiet, lbPoll = 100*time.Millisecond, 20*time.Millisecond }

// only returns the one load balancer of a test.
func (f *lbFake) only() *fLB {
	for _, lb := range f.lbs {
		return lb
	}
	return nil
}

// checkLive: the running HAProxy has exactly what is saved, and `has` is in it.
func (f *lbFake) checkLive(has, hasNot string) func(*terraform.State) error {
	return func(*terraform.State) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		lb := f.only()
		if lb == nil {
			return fmt.Errorf("no load balancer")
		}
		if saved := lbConfigOf(lb); saved != lb.live {
			return fmt.Errorf("saved but not live\nsaved: %s\nlive:  %s", saved, lb.live)
		}
		if !strings.Contains(lb.live, has) || (hasNot != "" && strings.Contains(lb.live, hasNot)) {
			return fmt.Errorf("live configuration should have %q and not %q: %s", has, hasNot, lb.live)
		}
		return nil
	}
}

func lbApplyConfig(srv *fake.Server, statsPort, weight int, more string) string {
	return srv.ProviderConfig() + fmt.Sprintf(`
resource "cloudops_load_balancer" "test" {
  name       = "live-lb"
  server_id  = %q
  lb_type    = "external"
  stats_port = %d
}
resource "cloudops_lb_backend_pool" "web" {
  lb_id = cloudops_load_balancer.test.id
  name  = "web"
}
resource "cloudops_lb_listener" "http" {
  lb_id           = cloudops_load_balancer.test.id
  name            = "http"
  port            = 80
  protocol        = "HTTP"
  default_pool_id = cloudops_lb_backend_pool.web.id
}
resource "cloudops_lb_target" "a" {
  lb_id      = cloudops_load_balancer.test.id
  pool_id    = cloudops_lb_backend_pool.web.id
  ip_address = "10.1.2.3"
  port       = 8080
  weight     = %d
}
%s`, lbTestServerID, statsPort, weight, more)
}

const lbSecondTarget = `
resource "cloudops_lb_target" "b" {
  lb_id      = cloudops_load_balancer.test.id
  pool_id    = cloudops_lb_backend_pool.web.id
  ip_address = "10.1.2.4"
  port       = 8080
}
resource "cloudops_lb_backend_pool" "api" {
  lb_id = cloudops_load_balancer.test.id
  name  = "api"
}
resource "cloudops_lb_rule" "api" {
  lb_id           = cloudops_load_balancer.test.id
  listener_id     = cloudops_lb_listener.http.id
  name            = "api"
  priority        = 10
  condition_type  = "path_prefix"
  condition_value = "/api"
  target_pool_id  = cloudops_lb_backend_pool.api.id
}
`

// Every change Terraform makes must reach the running HAProxy.
func TestAccLBChangesGoLive(t *testing.T) {
	srv := fake.New()
	defer srv.Close()
	f := lbRegisterFake(srv)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: lbApplyConfig(srv, 8404, 100, ""), Check: f.checkLive("10.1.2.3", lbBootstrapName)},
			{Config: lbApplyConfig(srv, 8404, 7, lbSecondTarget), Check: f.checkLive("10.1.2.4", "")},
			{Config: lbApplyConfig(srv, 8404, 7, ""), Check: f.checkLive("10.1.2.3", "10.1.2.4")},
			{Config: lbApplyConfig(srv, 9404, 7, ""), Check: f.checkLive("9404", "")},
		},
	})
}

// A failed job is an error that says the change is saved and not live.
func TestAccLBApplyFailureIsShown(t *testing.T) {
	srv := fake.New()
	defer srv.Close()
	f := lbRegisterFake(srv)
	fails := func(v bool) func() {
		return func() {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.only().applyFails = v
		}
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: lbApplyConfig(srv, 8404, 100, "")},
			{PreConfig: fails(true), Config: lbApplyConfig(srv, 8404, 7, ""),
				ExpectError: regexp.MustCompile(`(?s)does not run it yet.*runner job 7\s+failed`)},
			{PreConfig: fails(false), Config: lbApplyConfig(srv, 8404, 8, ""), Check: f.checkLive(`"weight":8`, "")},
		},
	})
}

func lbTestClient(t *testing.T, srv *fake.Server) *client.Client {
	t.Helper()
	c, err := client.New(client.Config{Endpoint: srv.URL, Token: fake.Token})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// Changes made at the same moment share one job, and none is refused.
func TestLBApplyOncePerBatch(t *testing.T) {
	srv := fake.New()
	defer srv.Close()
	f := lbRegisterFake(srv)
	id := f.seedActive("batch", "external", "")
	c, ctx := lbTestClient(t, srv), context.Background()

	var wg sync.WaitGroup
	for i := range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := lbSave(ctx, c, id, func() error {
				_, err := c.AddLBPool(ctx, id, client.LBBackendPoolCreate{Name: fmt.Sprintf("p%d", i), Algorithm: "roundrobin"})
				return err
			})
			if err == nil {
				err = lbApply(ctx, c, id, "")
			}
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n := f.only().applyCount; n != 1 {
		t.Errorf("%d applies for ten changes at one moment, want 1", n)
	}
	if err := f.checkLive("p9", "")(nil); err != nil {
		t.Error(err)
	}
}

// An edit during somebody else's job waits for it. A delete whose apply failed in
// an earlier run is applied when Terraform runs it again.
func TestLBSaveWaitsAndRetriesLeftovers(t *testing.T) {
	srv := fake.New()
	defer srv.Close()
	f := lbRegisterFake(srv)
	id := f.seedActive("busy", "external", "")
	c, ctx := lbTestClient(t, srv), context.Background()

	f.only().status = "updating"
	desc := "x"
	if err := lbSave(ctx, c, id, func() error {
		_, err := c.UpdateLoadBalancer(ctx, id, client.LoadBalancerUpdate{Description: &desc})
		return err
	}); err != nil {
		t.Fatal(err)
	}

	lbGates.Delete(id) // a new run of the provider
	f.only().live = "the previous configuration"
	if err := lbApply(ctx, c, id, ""); err != nil {
		t.Fatal(err)
	}
	if err := lbApply(ctx, c, id, ""); err != nil {
		t.Fatal(err)
	}
	if n := f.only().applyCount; n != 1 {
		t.Errorf("%d applies, want one for the leftover and none after it", n)
	}
}
