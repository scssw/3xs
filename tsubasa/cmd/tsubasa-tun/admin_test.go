// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0

package main

import (
	"encoding/json"
	"net"
	"net/http"
	"testing"

	"github.com/AFK-in-RL/tsubasa/conf"
	"github.com/AFK-in-RL/tsubasa/relay"
)

func TestPeersEmailOverride(t *testing.T) {
	doc, err := conf.Parse([]byte(`
[p0]
email = "Y3:15300-12.20"
password = "secret-password-1"
ips = ["10.9.0.2"]
`))
	if err != nil {
		t.Fatalf("parse peers: %v", err)
	}
	peers, err := peersFromDoc(doc, func(s string) []byte { return []byte(s) })
	if err != nil {
		t.Fatalf("peersFromDoc: %v", err)
	}
	if len(peers) != 1 || peers[0].Name != "Y3:15300-12.20" {
		t.Fatalf("unexpected peers: %+v", peers)
	}
}

func TestAdminServerTCPStats(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen ephemeral: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	tr := relay.NewTrafficTracker("user1@test")
	tr.AddUp("user1@test", 321)
	tr.AddDown("user1@test", 654)

	stop, err := startAdminServer(addr, tr)
	if err != nil {
		t.Fatalf("startAdminServer: %v", err)
	}
	defer stop()

	resp, err := http.Get("http://" + addr + "/stats?reset=1")
	if err != nil {
		t.Fatalf("GET /stats: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	var snap relay.ServerTrafficSnapshot
	if err := json.NewDecoder(resp.Body).Decode(&snap); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if snap.TotalUp != 321 || snap.TotalDown != 654 || len(snap.Peers) != 1 || snap.Peers[0].Name != "user1@test" {
		t.Fatalf("unexpected snap: %+v", snap)
	}
}
