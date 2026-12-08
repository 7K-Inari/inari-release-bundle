//go:build e2e

package suite

import (
	"errors"
	"testing"
)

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

func TestReadyLeaseHolderRejectsStaleAndUnreadyPods(t *testing.T) {
	notFound := errors.New("pod not found")
	for _, test := range []struct {
		name   string
		holder string
		ready  string
		err    error
		want   string
	}{
		{name: "current ready leader", holder: "agent-new", ready: "true", want: "agent-new"},
		{name: "stale deleted leader", holder: "agent-old", err: notFound},
		{name: "unready leader", holder: "agent-new", ready: "false"},
		{name: "empty holder", ready: "true"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := readyLeaseHolder(test.holder, test.ready, test.err); got != test.want {
				t.Fatalf("readyLeaseHolder() = %q, want %q", got, test.want)
			}
		})
	}
}
