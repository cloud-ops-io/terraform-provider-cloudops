package provider

import (
	"strings"
	"testing"

	"github.com/cloud-ops-io/terraform-provider-cloudops/internal/client"
)

// A failed upgrade that changed nothing ends in "running" on the old version:
// that must be an error with the backend's reason, not a success.
func TestK8sUpgradeOutcome(t *testing.T) {
	reason := "The upgrade to v1.34.3 did not succeed (job #7: failed)."
	c := &client.KubernetesCluster{ID: "c1", KubernetesVersion: "v1.34.0", StatusMessage: &reason}

	err := k8sUpgradeOutcome(c, "v1.34.3")
	if err == nil || !strings.Contains(err.Error(), "still on v1.34.0") || !strings.Contains(err.Error(), reason) {
		t.Fatalf("want an error naming the version and the reason, got %v", err)
	}
	for _, want := range []string{"v1.34.0", "1.34.0"} {
		if err := k8sUpgradeOutcome(c, want); err != nil {
			t.Fatalf("%s is what it runs: %v", want, err)
		}
	}
}
