//go:build e2e

package suite

import "testing"

func TestLeaseAcquisitionCounts(t *testing.T) {
	logs := `{"msg":"leaderlease: acquired","lease":"tzf-reconcile"}
{"msg":"leaderlease: acquired","lease":"approvals-expiry"}
{"msg":"leaderlease: acquired","lease":"tzf-reconcile"}`
	got := leaseAcquisitionCounts(logs)
	if got["tzf-reconcile"] != 2 || got["approvals-expiry"] != 1 {
		t.Fatalf("counts = %#v", got)
	}
	if len(got) != 2 {
		t.Fatalf("lease count = %d, want 2", len(got))
	}
}
