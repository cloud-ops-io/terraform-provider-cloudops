package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"

	"github.com/cloud-ops-io/terraform-provider-cloudops/internal/client"
)

// The API saves a listener, pool, target or rule without touching the running
// HAProxy; POST /apply sends the saved configuration there, as a job, and until
// that job ends the API refuses further edits. So every change here is saved
// with lbSave and then made live with lbApply, which does one apply for all
// changes that Terraform makes at the same time.
var (
	lbQuiet        = 2 * time.Second // wait for changes made at the same time
	lbPoll         = 2 * time.Second
	lbApplyTimeout = 15 * time.Minute
)

// lbGate orders one load balancer's edits (shared) and applies (exclusive).
type lbGate struct {
	sync.RWMutex
	count sync.Mutex
	saved int // edits saved so far

	// What the last apply covered, and how it ended. Written under the exclusive lock.
	applied int
	err     error
}

var lbGates sync.Map // load balancer id -> *lbGate

func lbGateFor(lbID string) *lbGate {
	g, _ := lbGates.LoadOrStore(lbID, &lbGate{})
	return g.(*lbGate)
}

// lbLock takes a lock with one of its Try functions, and gives up when the run is
// canceled: the holder can be waiting minutes for a job.
func lbLock(ctx context.Context, try func() bool) error {
	for !try() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return nil
}

// lbSave runs one edit. When the load balancer is busy with a job that somebody
// else started, it waits for that job and tries again.
func lbSave(ctx context.Context, c *client.Client, lbID string, edit func() error) error {
	g := lbGateFor(lbID)
	if err := lbLock(ctx, g.TryRLock); err != nil {
		return err
	}
	defer g.RUnlock()
	deadline := time.Now().Add(lbApplyTimeout)
	for {
		err := edit()
		if err == nil {
			g.count.Lock()
			g.saved++
			g.count.Unlock()
			return nil
		}
		if !lbBusy(err) || time.Now().After(deadline) {
			return err
		}
		if _, werr := lbSettled(ctx, c, lbID); werr != nil {
			return werr
		}
	}
}

// lbBusy: the API refused because a job is running on the load balancer.
func lbBusy(err error) bool {
	var apiErr *client.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadRequest {
		return false
	}
	return strings.Contains(apiErr.Detail, "is currently updating") ||
		strings.Contains(apiErr.Detail, "is currently provisioning")
}

func lbSettled(ctx context.Context, c *client.Client, lbID string) (*client.LoadBalancer, error) {
	var last *client.LoadBalancer
	err := client.WaitFor(ctx, lbApplyTimeout, lbPoll, fmt.Sprintf("load balancer %s to finish its job", lbID),
		func(ctx context.Context) (client.WaitState, error) {
			lb, err := c.GetLoadBalancer(ctx, lbID)
			if err != nil {
				return client.WaitState{}, err
			}
			last = lb
			return client.WaitState{Done: lb.Status != "updating" && lb.Status != "provisioning", Status: lb.Status}, nil
		})
	return last, err
}

// lbApply makes everything saved so far live and waits for the result. poolID
// names the pool a change is in, or is empty: a pool that no listener or rule
// uses takes no traffic, and goes live with the listener or rule that uses it.
func lbApply(ctx context.Context, c *client.Client, lbID, poolID string) error {
	g := lbGateFor(lbID)
	g.count.Lock()
	mine := g.saved
	g.count.Unlock()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(lbQuiet):
	}
	if err := lbLock(ctx, g.TryLock); err != nil {
		return err
	}
	defer g.Unlock()
	if mine > 0 && g.applied >= mine {
		return g.err
	}
	lb, err := lbSettled(ctx, c, lbID)
	if client.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if poolID != "" && !lbPoolInUse(lb, poolID) {
		return nil
	}
	// Nothing saved in this run: a delete that found its object gone already. An
	// earlier run may have deleted it and then failed to apply.
	if mine == 0 && !lb.HasUnappliedChanges {
		return nil
	}
	covers := g.saved // no edit runs while the exclusive lock is held
	for {
		_, err = c.ApplyLoadBalancer(ctx, lbID)
		if !lbBusy(err) {
			break
		}
		if _, err = lbSettled(ctx, c, lbID); err != nil {
			return err
		}
	}
	if err == nil {
		if lb, err = lbSettled(ctx, c, lbID); err == nil && lb.Status == "error" {
			err = errors.New("the configuration job failed")
			if lb.StatusMessage != nil && *lb.StatusMessage != "" {
				err = errors.New(*lb.StatusMessage)
			}
		}
	}
	g.applied, g.err = covers, err
	return err
}

func lbPoolInUse(lb *client.LoadBalancer, poolID string) bool {
	for _, l := range lb.Listeners {
		if l.DefaultPoolID != nil && *l.DefaultPoolID == poolID {
			return true
		}
		for _, r := range l.Rules {
			if r.TargetPoolID == poolID {
				return true
			}
		}
	}
	return false
}

// lbMakeLive is lbApply for a resource's Create, Update or Delete. The change
// itself is saved already, so a failure says that and what to do.
func lbMakeLive(ctx context.Context, c *client.Client, diags *diag.Diagnostics, lbID, poolID string) {
	if err := lbApply(ctx, c, lbID, poolID); err != nil {
		diags.AddError("Saved, but the load balancer does not run it yet",
			fmt.Sprintf("The change to load balancer %s is saved in Cloud-Ops, but applying it failed, so "+
				"HAProxy still runs the previous configuration: %s\n\nRemove the cause, then press Apply on "+
				"the load balancer's page in the console.", lbID, err))
	}
}
