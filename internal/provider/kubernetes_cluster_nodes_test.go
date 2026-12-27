package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/cloud-ops-io/terraform-provider-cloudops/internal/fake"
)

// A worker added or removed outside Terraform never plans a new cluster, and one
// changed in the config is added or removed in place (CLIENT-3). Every step is a
// real `terraform plan` and `apply` against the fake API.

const (
	k8sRef = "cloudops_kubernetes_cluster.test"
	wk1    = k8sTestServerWk
	wk2    = "33333333-3333-3333-3333-333333333333"
	wk3    = "44444444-4444-4444-4444-444444444444"
)

type k8sScaleFake struct {
	srv   *fake.Server
	id    string
	fail  bool     // the next scale job fails
	calls []string // "add <server>" and "remove <server>"
}

func newK8sScaleFake() *k8sScaleFake {
	f := &k8sScaleFake{srv: fake.New()}
	k8sRegisterFake(f.srv)
	f.srv.Handle("POST /api/kubernetes/{id}/scale", f.scale)
	return f
}

// scale answers as the backend does, with the job already finished: a failed add
// keeps the node as "failed", a failed remove keeps it, and both end in "running".
func (f *k8sScaleFake) scale(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action  string              `json:"action"`
		Nodes   []map[string]string `json:"nodes"`
		NodeIDs []string            `json:"node_ids"`
	}
	it := f.srv.Get(k8sColl, k8sPathID(r))
	if json.NewDecoder(r.Body).Decode(&in) != nil || it == nil || it["status"] != "running" {
		k8sErr(w, 400, "Cannot scale cluster")
		return
	}
	nodes := k8sFakeNodes(it)
	status, message := "ready", "Scale finished"
	if f.fail {
		status, message = "failed", "Scale "+in.Action+" failed"
	}
	for _, n := range in.Nodes {
		if n["role"] != "worker" {
			k8sErr(w, 400, "Only worker nodes can be added to a running cluster")
			return
		}
		f.calls = append(f.calls, "add "+n["server_id"])
		nodes = append(nodes, k8sFakeNode(n["server_id"], "worker", status))
	}
	for _, id := range in.NodeIDs {
		server := strings.TrimPrefix(id, "node-")
		f.calls = append(f.calls, "remove "+server)
		if !f.fail {
			nodes = withoutServer(nodes, server)
		}
	}
	workers := 0
	for _, n := range nodes {
		if n.(map[string]any)["role"] == "worker" {
			workers++
		}
	}
	if workers == 0 {
		k8sErr(w, 400, "Must keep at least one worker node")
		return
	}
	f.fail = false
	it["nodes"], it["status_message"] = nodes, message
	f.srv.Seed(k8sColl, it)
	k8sJSON(w, 200, it)
}

func k8sFakeNode(server, role, status string) map[string]any {
	return map[string]any{"id": "node-" + server, "server_id": server, "role": role, "status": status}
}

func k8sFakeNodes(it fake.Item) []any {
	var out []any
	for _, n := range it["nodes"].([]any) {
		m := n.(map[string]any)
		status, _ := m["status"].(string)
		if status == "" {
			status = "ready"
		}
		out = append(out, k8sFakeNode(m["server_id"].(string), m["role"].(string), status))
	}
	return out
}

func withoutServer(nodes []any, server string) []any {
	var out []any
	for _, n := range nodes {
		if n.(map[string]any)["server_id"] != server {
			out = append(out, n)
		}
	}
	return out
}

// console changes the workers behind Terraform's back.
func (f *k8sScaleFake) console(t *testing.T, add, remove string) func() {
	return func() {
		it := f.srv.Get(k8sColl, f.id)
		if it == nil {
			t.Fatal("the cluster is gone: it was replaced")
		}
		nodes := withoutServer(k8sFakeNodes(it), remove)
		if add != "" {
			nodes = append(nodes, k8sFakeNode(add, "worker", "ready"))
		}
		it["nodes"] = nodes
		f.srv.Seed(k8sColl, it)
	}
}

// made checks the scale calls since the last check, and that there were no others.
func (f *k8sScaleFake) made(want ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		got := f.calls
		f.calls = nil
		if strings.Join(got, "; ") != strings.Join(want, "; ") {
			return fmt.Errorf("scale calls: got %q, want %q", got, want)
		}
		return nil
	}
}

func (f *k8sScaleFake) config(name string, nodes ...string) string {
	return f.srv.ProviderConfig() + fmt.Sprintf(`
resource "cloudops_kubernetes_cluster" "test" {
  name  = %q
  nodes = [%s]
}
`, name, strings.Join(nodes, ", "))
}

func cp(id string) string { return fmt.Sprintf(`{ server_id = %q, role = "control_plane" }`, id) }
func wk(id string) string { return fmt.Sprintf(`{ server_id = %q, role = "worker" }`, id) }

func nodeCounts(configured, current int) resource.TestCheckFunc {
	return resource.ComposeAggregateTestCheckFunc(
		resource.TestCheckResourceAttr(k8sRef, "nodes.#", fmt.Sprint(configured)),
		resource.TestCheckResourceAttr(k8sRef, "current_nodes.#", fmt.Sprint(current)))
}

func TestAccKubernetesClusterWorkers(t *testing.T) {
	f := newK8sScaleFake()
	defer f.srv.Close()
	const a = k8sTestServerCP
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: f.config("c", cp(a), wk(wk1)), Check: remember(k8sRef, &f.id)},
			{ // Added in the console: nothing to do, and it stays.
				PreConfig:        f.console(t, wk2, ""),
				Config:           f.config("c", cp(a), wk(wk1)),
				ConfigPlanChecks: planned(k8sRef, plancheck.ResourceActionNoop),
				Check:            resource.ComposeAggregateTestCheckFunc(same(k8sRef, &f.id), nodeCounts(2, 3), f.made()),
			},
			{ // Another change leaves it alone too.
				Config:           f.config("renamed", cp(a), wk(wk1)),
				ConfigPlanChecks: planned(k8sRef, plancheck.ResourceActionUpdate),
				Check:            resource.ComposeAggregateTestCheckFunc(same(k8sRef, &f.id), nodeCounts(2, 3), f.made()),
			},
			{ // The config catches up: state only.
				Config:           f.config("renamed", cp(a), wk(wk1), wk(wk2)),
				ConfigPlanChecks: planned(k8sRef, plancheck.ResourceActionUpdate),
				Check:            resource.ComposeAggregateTestCheckFunc(same(k8sRef, &f.id), nodeCounts(3, 3), f.made()),
			},
			{ // Removed in the console, still in the config: added again.
				PreConfig:        f.console(t, "", wk2),
				Config:           f.config("renamed", cp(a), wk(wk1), wk(wk2)),
				ConfigPlanChecks: planned(k8sRef, plancheck.ResourceActionUpdate),
				Check:            resource.ComposeAggregateTestCheckFunc(same(k8sRef, &f.id), nodeCounts(3, 3), f.made("add "+wk2)),
			},
			{ // All workers swapped: the new one joins before the others leave.
				Config:           f.config("renamed", cp(a), wk(wk3)),
				ConfigPlanChecks: planned(k8sRef, plancheck.ResourceActionUpdate),
				Check: resource.ComposeAggregateTestCheckFunc(same(k8sRef, &f.id), nodeCounts(2, 2),
					f.made("add "+wk3, "remove "+wk1, "remove "+wk2)),
			},
			{ // Another control plane: refused at plan, never a new cluster.
				Config:      f.config("renamed", cp(wk1), wk(wk3)),
				ExpectError: regexp.MustCompile(`These servers of a running cluster can't be changed`),
			},
			{ // So is a second role on a server.
				Config:      f.config("renamed", cp(a), wk(a), wk(wk3)),
				ExpectError: regexp.MustCompile(`These servers of a running cluster can't be changed`),
			},
			{ // A control plane known only at apply is refused there, before anything changes.
				Config: fmt.Sprintf("resource \"terraform_data\" \"s\" { input = %q }\n", wk1) +
					f.config("again", `{ server_id = terraform_data.s.output, role = "control_plane" }`, wk(wk3)),
				ExpectError: regexp.MustCompile(`These servers of a running cluster can't be changed`),
			},
			{Config: f.config("renamed", cp(a), wk(wk3)), Check: resource.ComposeAggregateTestCheckFunc(same(k8sRef, &f.id), f.made())},
		},
	})
}

// A failed scale leaves the cluster "running". The apply still fails, and the state
// does not claim a worker that did not join, or forget one that did not leave.
func TestAccKubernetesClusterWorkerJobFails(t *testing.T) {
	f := newK8sScaleFake()
	defer f.srv.Close()
	const a = k8sTestServerCP
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: f.config("c", cp(a), wk(wk1)), Check: remember(k8sRef, &f.id)},
			{
				PreConfig:   func() { f.fail = true },
				Config:      f.config("c", cp(a), wk(wk1), wk(wk2)),
				ExpectError: regexp.MustCompile(`did\s+not\s+join\s+the\s+cluster:\s+Scale\s+add\s+failed`),
			},
			{ // The half-joined server has to go first.
				Config:      f.config("c", cp(a), wk(wk1), wk(wk2)),
				ExpectError: regexp.MustCompile(`did\s+not\s+finish\s+joining`),
			},
			{
				PreConfig: f.console(t, "", wk2),
				Config:    f.config("c", cp(a), wk(wk1), wk(wk2)),
				Check:     resource.ComposeAggregateTestCheckFunc(same(k8sRef, &f.id), nodeCounts(3, 3)),
			},
			{
				PreConfig:   func() { f.fail = true },
				Config:      f.config("c", cp(a), wk(wk1)),
				ExpectError: regexp.MustCompile(`is\s+still\s+in\s+the\s+cluster:\s+Scale\s+remove\s+failed`),
			},
			{
				Config: f.config("c", cp(a), wk(wk1)),
				Check:  resource.ComposeAggregateTestCheckFunc(same(k8sRef, &f.id), nodeCounts(2, 2)),
			},
		},
	})
}

// An import, like a state from an older provider, can hold a worker the config
// never had. It is not removed on that word; after one apply the config counts.
func TestAccKubernetesClusterImportedWithMoreWorkers(t *testing.T) {
	f := newK8sScaleFake()
	defer f.srv.Close()
	const a = k8sTestServerCP
	f.id = f.srv.Seed(k8sColl, k8sRunningItem(a, wk1, wk2))
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:             f.config("c", cp(a), wk(wk1)),
				ResourceName:       k8sRef,
				ImportState:        true,
				ImportStateIdFunc:  func(*terraform.State) (string, error) { return f.id, nil },
				ImportStatePersist: true,
			},
			{
				Config:           f.config("c", cp(a), wk(wk1)),
				ConfigPlanChecks: planned(k8sRef, plancheck.ResourceActionUpdate),
				Check:            resource.ComposeAggregateTestCheckFunc(same(k8sRef, &f.id), nodeCounts(2, 3), f.made()),
			},
			{
				Config: f.config("c", cp(a), wk(wk1), wk(wk3)),
				Check:  resource.ComposeAggregateTestCheckFunc(same(k8sRef, &f.id), nodeCounts(3, 4), f.made("add "+wk3)),
			},
			{
				Config: f.config("c", cp(a), wk(wk1)),
				Check:  resource.ComposeAggregateTestCheckFunc(same(k8sRef, &f.id), nodeCounts(2, 3), f.made("remove "+wk3)),
			},
		},
	})
}

func k8sRunningItem(controlPlane string, workers ...string) fake.Item {
	nodes := []any{k8sFakeNode(controlPlane, "control_plane", "ready")}
	for _, w := range workers {
		nodes = append(nodes, k8sFakeNode(w, "worker", "ready"))
	}
	return fake.Item{
		"name": "c", "status": "running", "nodes": nodes, "is_imported": false,
		"kubernetes_version": "v1.34.3", "cni_plugin": "calico", "container_runtime": "containerd",
		"kube_proxy_mode": "ipvs", "pod_cidr": "10.233.64.0/18", "service_cidr": "10.233.0.0/18",
		"dns_domain": "cluster.local", "auto_renew_certificates": true,
		"addons": map[string]any{
			"dashboard": false, "helm_enabled": true, "ingress_nginx_enabled": true,
			"metallb_enabled": false, "metallb_ip_range": "", "metrics_server_enabled": true,
		},
		"created_at": "2026-01-01T00:00:00Z", "updated_at": "2026-01-01T00:00:00Z",
	}
}
