package provider

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/cloud-ops-io/terraform-provider-cloudops/internal/client"
)

// Workers join and leave a cluster outside Terraform too: in the console, or with
// an agent. `nodes` used to follow that and any difference forced replacement, so
// the next apply destroyed the whole cluster.
//
// Now `nodes` in the state is what the CONFIG asked for, less the workers that are
// gone; `current_nodes` is what the cluster has. A changed worker is added or
// removed in place. A worker that only the platform knows is never touched. The
// other servers can't be changed on a running cluster, and that is refused rather
// than planned as a replacement.
//
// A state written before this can hold workers the config never had. It carries no
// mark (placementKey, see host_placement.go), and no worker is removed on its word.

const k8sFixedNodesDetail = "Only servers that are workers and nothing else can be added to or removed from a " +
	"running cluster. This change touches a control-plane server, or gives a server another role. The provider " +
	"does not replace the cluster for that, because all its data would be lost. Put the earlier servers and " +
	"roles back. If you do want a new cluster, destroy this one first " +
	"(`terraform destroy -target=ADDRESS`), then apply."

type k8sNodeChange struct {
	add, remove []string // server ids, workers only
	fixed       bool     // something other than a plain worker changes
}

func k8sCompareNodes(from, to []k8sNodeModel) k8sNodeChange {
	before, after := k8sRolesByServer(from), k8sRolesByServer(to)
	var c k8sNodeChange
	for id, roles := range after {
		switch {
		case before[id] == roles:
		case before[id] == "" && roles == "worker":
			c.add = append(c.add, id)
		default:
			c.fixed = true
		}
	}
	for id, roles := range before {
		if after[id] != "" {
			continue
		}
		if roles == "worker" {
			c.remove = append(c.remove, id)
		} else {
			c.fixed = true
		}
	}
	sort.Strings(c.add)
	sort.Strings(c.remove)
	return c
}

// k8sRolesByServer joins the roles of each server: one can hold several.
func k8sRolesByServer(nodes []k8sNodeModel) map[string]string {
	lists := map[string][]string{}
	for _, n := range nodes {
		id := n.ServerID.ValueString()
		lists[id] = append(lists[id], n.Role.ValueString())
	}
	out := make(map[string]string, len(lists))
	for id, roles := range lists {
		sort.Strings(roles)
		out[id] = strings.Join(roles, "+")
	}
	return out
}

type k8sNodesModifier struct{}

func (k8sNodesModifier) Description(context.Context) string {
	return "Workers are added and removed in place; any other change to a running cluster's servers is refused."
}

func (m k8sNodesModifier) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (k8sNodesModifier) PlanModifySet(ctx context.Context, req planmodifier.SetRequest, resp *planmodifier.SetResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() || req.PlanValue.Equal(req.StateValue) ||
		req.StateValue.IsNull() || req.PlanValue.IsUnknown() {
		return // create, destroy, no change, or not known yet: Update checks again
	}
	var before, after []k8sNodeModel
	resp.Diagnostics.Append(req.StateValue.ElementsAs(ctx, &before, false)...)
	resp.Diagnostics.Append(req.PlanValue.ElementsAs(ctx, &after, false)...)
	fromConfig, diags := placementIsFromConfig(ctx, req.Private)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	for _, n := range after {
		if n.ServerID.IsUnknown() || n.Role.IsUnknown() {
			return // Update checks again
		}
	}
	change := k8sCompareNodes(before, after)
	if change.fixed {
		resp.Diagnostics.AddAttributeError(req.Path, "These servers of a running cluster can't be changed", k8sFixedNodesDetail)
		return
	}
	if !fromConfig && len(change.remove) > 0 {
		resp.Diagnostics.AddAttributeWarning(req.Path, "Workers not removed",
			fmt.Sprintf("The cluster has workers that the configuration does not: %s. This state was imported or "+
				"written by an older provider version, so the provider can't tell whether you removed them from the "+
				"configuration or they were added outside Terraform. It leaves them in the cluster, only the state is "+
				"updated. To remove one, remove it from the cluster in the CloudOps console.",
				strings.Join(change.remove, ", ")))
	}
}

// k8sNodesAfterRead is `nodes` for the refreshed state: as it was, less the workers
// that left the cluster, so that the next plan adds them again. An import has none
// yet and takes what the cluster has.
func k8sNodesAfterRead(ctx context.Context, known types.Set, current []client.ClusterNode) types.Set {
	if known.IsNull() || known.IsUnknown() {
		return k8sFlattenNodes(current)
	}
	var nodes []k8sNodeModel
	if diags := known.ElementsAs(ctx, &nodes, false); diags.HasError() || len(current) == 0 {
		return known
	}
	there := map[string]bool{}
	for _, n := range current {
		there[n.ServerID] = true
	}
	roles := k8sRolesByServer(nodes)
	keep := make([]attr.Value, 0, len(nodes))
	for i, element := range known.Elements() {
		id := nodes[i].ServerID.ValueString()
		if there[id] || roles[id] != "worker" {
			keep = append(keep, element)
		}
	}
	return types.SetValueMust(known.ElementType(ctx), keep)
}

// scaleWorkers adds first, so that all workers can be swapped in one apply: the
// platform keeps at least one.
func (r *KubernetesClusterResource) scaleWorkers(ctx context.Context, id string, change k8sNodeChange, timeout time.Duration) error {
	if len(change.add)+len(change.remove) == 0 {
		return nil
	}
	cluster, err := k8sWaitForRunning(ctx, r.client, id, "cluster to be ready for a worker change", timeout)
	if err != nil {
		return err
	}

	var missing []string
	for _, server := range change.add {
		switch n := k8sNodeOf(cluster, server); {
		case n == nil:
			missing = append(missing, server)
		case n.Status == "failed":
			return fmt.Errorf("server %s did not finish joining the cluster in an earlier attempt. "+
				"Remove it from the cluster in the CloudOps console, then apply again", server)
		} // otherwise it was added outside Terraform and the config catches up
	}
	if len(missing) > 0 {
		if _, err := r.client.AddKubernetesWorkers(ctx, id, missing); err != nil {
			return fmt.Errorf("adding workers: %w", err)
		}
		if cluster, err = k8sWaitForRunning(ctx, r.client, id, "adding workers", timeout); err != nil {
			return err
		}
		// A failed scale also ends in "running": only the node tells.
		for _, server := range missing {
			if n := k8sNodeOf(cluster, server); n == nil || n.Status == "failed" {
				return fmt.Errorf("server %s did not join the cluster: %s", server, k8sReason(cluster))
			}
		}
	}

	var nodeIDs []string
	for _, server := range change.remove {
		if n := k8sNodeOf(cluster, server); n != nil {
			nodeIDs = append(nodeIDs, n.ID)
		}
	}
	if len(nodeIDs) == 0 {
		return nil
	}
	if _, err := r.client.RemoveKubernetesNodes(ctx, id, nodeIDs); err != nil {
		return fmt.Errorf("removing workers: %w", err)
	}
	if cluster, err = k8sWaitForRunning(ctx, r.client, id, "removing workers", timeout); err != nil {
		return err
	}
	for _, server := range change.remove {
		if k8sNodeOf(cluster, server) != nil {
			return fmt.Errorf("server %s is still in the cluster: %s", server, k8sReason(cluster))
		}
	}
	return nil
}

func k8sNodeOf(c *client.KubernetesCluster, serverID string) *client.ClusterNode {
	for i := range c.Nodes {
		if c.Nodes[i].ServerID == serverID {
			return &c.Nodes[i]
		}
	}
	return nil
}

func k8sReason(c *client.KubernetesCluster) string {
	if c.StatusMessage != nil && *c.StatusMessage != "" {
		return *c.StatusMessage
	}
	return "no reason given"
}
