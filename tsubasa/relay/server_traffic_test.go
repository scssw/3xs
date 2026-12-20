// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0

package relay

import (
	"testing"
)

func TestTrafficTrackerSnapshotAndReset(t *testing.T) {
	tr := NewTrafficTracker("alice@example.com", "bob")
	tr.AddUp("alice@example.com", 1024)
	tr.AddDown("alice@example.com", 4096)
	tr.AddUp("bob", 500)

	snap := tr.Snapshot(false)
	if snap.TotalUp != 1524 || snap.TotalDown != 4096 {
		t.Fatalf("unexpected totals: up=%d down=%d", snap.TotalUp, snap.TotalDown)
	}
	if len(snap.Peers) != 2 {
		t.Fatalf("expected 2 peers, got %d", len(snap.Peers))
	}
	if snap.Peers[0].Name != "alice@example.com" || snap.Peers[0].Up != 1024 || snap.Peers[0].Down != 4096 || !snap.Peers[0].Online {
		t.Fatalf("unexpected alice snapshot: %+v", snap.Peers[0])
	}

	delta := tr.Snapshot(true)
	if delta.TotalUp != 1524 || delta.TotalDown != 4096 {
		t.Fatalf("unexpected reset delta: %+v", delta)
	}
	after := tr.Snapshot(false)
	if after.TotalUp != 0 || after.TotalDown != 0 {
		t.Fatalf("expected zeroed totals after reset, got %+v", after)
	}
	if after.Peers[0].Up != 0 || after.Peers[0].Down != 0 {
		t.Fatalf("expected zeroed peer counters after reset, got %+v", after.Peers[0])
	}
}
