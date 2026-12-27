package service

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/xray"
)

func TestNormalizeAndBuildTsubasaTOMLs(t *testing.T) {
	inbound := &model.Inbound{
		Id:       3,
		Port:     15300,
		Listen:   "0.0.0.0",
		Protocol: model.Tsubasa,
		Enable:   true,
		Settings: `{
			"tunAddr": "10.9.3.1/24",
			"fec": true,
			"obfs": true,
			"streams": true,
			"gateway": true,
			"clients": [
				{"email": "Y3:15300-12.20", "password": "pw-active-1", "enable": true},
				{"email": "expired@user", "password": "pw-expired-2", "enable": true, "expiryTime": 1000},
				{"email": "disabled@user", "password": "pw-disabled-3", "enable": false},
				{"email": "quota@user", "password": "pw-quota-4", "enable": true, "totalGB": 1000}
			]
		}`,
		ClientStats: []xray.ClientTraffic{
			{Email: "Y3:15300-12.20", Enable: true, Up: 100, Down: 200, Total: 10000},
			{Email: "quota@user", Enable: false, Up: 800, Down: 300, Total: 1000},
		},
	}

	if err := NormalizeTsubasaInboundSettings(inbound); err != nil {
		t.Fatalf("NormalizeTsubasaInboundSettings failed: %v", err)
	}

	var parsed TsubasaInboundSettings
	if err := json.Unmarshal([]byte(inbound.Settings), &parsed); err != nil {
		t.Fatalf("unmarshal normalized settings: %v", err)
	}
	if parsed.Clients[0].TunnelIP != "10.9.3.2" || parsed.Clients[1].TunnelIP != "10.9.3.3" {
		t.Fatalf("unexpected auto-assigned tunnel IPs: %+v", parsed.Clients)
	}

	exitToml, peersToml, activeCount, err := buildTsubasaTOMLs(inbound, "/etc/tsubasa/xui/peers-3.toml")
	if err != nil {
		t.Fatalf("buildTsubasaTOMLs failed: %v", err)
	}
	if activeCount != 1 {
		t.Fatalf("expected exactly 1 active client, got %d\npeers:\n%s", activeCount, peersToml)
	}
	if !strings.Contains(peersToml, `email = "Y3:15300-12.20"`) || !strings.Contains(peersToml, `password = "pw-active-1"`) {
		t.Fatalf("missing active client in peers.toml:\n%s", peersToml)
	}
	if strings.Contains(peersToml, "pw-expired-2") || strings.Contains(peersToml, "pw-disabled-3") || strings.Contains(peersToml, "pw-quota-4") {
		t.Fatalf("inactive client leaked into peers.toml:\n%s", peersToml)
	}
	if !strings.Contains(exitToml, `listen = ":15300"`) || !strings.Contains(exitToml, `tun = "tsub3"`) || !strings.Contains(exitToml, `transport = "udp"`) {
		t.Fatalf("unexpected exit.toml:\n%s", exitToml)
	}
	if strings.Contains(exitToml, "tcp-listen") {
		t.Fatalf("retired tcp-listen must not be emitted in 313.05 exit.toml:\n%s", exitToml)
	}

	// Inbound expiry should yield 0 active clients
	inbound.ExpiryTime = time.Now().Add(-time.Minute).Unix() * 1000
	_, _, activeCount, err = buildTsubasaTOMLs(inbound, "/etc/tsubasa/xui/peers-3.toml")
	if err != nil || activeCount != 0 {
		t.Fatalf("expired inbound should yield 0 active clients, got %d err=%v", activeCount, err)
	}
}

func TestNormalizeTsubasaRejectsDuplicatePassword(t *testing.T) {
	inbound := &model.Inbound{
		Id:       1,
		Port:     15300,
		Protocol: model.Tsubasa,
		Settings: `{"clients":[{"email":"a","password":"same","enable":true},{"email":"b","password":"same","enable":true}]}`,
	}
	if err := NormalizeTsubasaInboundSettings(inbound); err == nil {
		t.Fatal("expected error on duplicate client password")
	}
}

func TestNormalizeTsubasaHandlesStringTgID(t *testing.T) {
	inbound := &model.Inbound{
		Id:       5,
		Port:     15301,
		Protocol: model.Tsubasa,
		Enable:   true,
		Settings: `{
			"tunAddr": "10.9.5.1/24",
			"clients": [
				{"email": "c1", "password": "pw1", "tgId": 0, "enable": true, "tunnelIp": "10.9.5.2"},
				{"email": "c2", "password": "pw2", "tgId": "", "enable": true, "tunnelIp": ""}
			]
		}`,
	}
	if err := NormalizeTsubasaInboundSettings(inbound); err != nil {
		t.Fatalf("NormalizeTsubasaInboundSettings failed on empty string tgId: %v", err)
	}
	_, peersToml, active, err := buildTsubasaTOMLs(inbound, "/etc/tsubasa/xui/peers-5.toml")
	if err != nil {
		t.Fatalf("buildTsubasaTOMLs failed: %v", err)
	}
	if active != 2 || !strings.Contains(peersToml, `"10.9.5.3"`) {
		t.Fatalf("expected 2 active clients with auto-assigned 10.9.5.3, got active=%d\n%s", active, peersToml)
	}
}

func TestBuildTsubasaQuicLookWithTCPFallback(t *testing.T) {
	inbound := &model.Inbound{
		Id:       9,
		Port:     15220,
		Protocol: model.Tsubasa,
		Enable:   true,
		Settings: `{
			"tunAddr": "10.9.9.1/24",
			"transport": "udp",
			"tcpFallback": true,
			"look": "quic",
			"lookSite": "www.cloudflare.com:443",
			"connWindow": "16M",
			"tcpCert": "/should/be/ignored.crt",
			"tcpKey": "/should/be/ignored.key",
			"clients": [
				{"email": "u1", "password": "secret-pw-1", "enable": true}
			]
		}`,
	}
	exitToml, _, active, err := buildTsubasaTOMLs(inbound, "/etc/tsubasa/xui/peers-9.toml")
	if err != nil || active != 1 {
		t.Fatalf("buildTsubasaTOMLs failed: active=%d err=%v", active, err)
	}
	if !strings.Contains(exitToml, `look = "quic"`) || !strings.Contains(exitToml, `obfs = false`) || !strings.Contains(exitToml, `transport = "udp"`) || !strings.Contains(exitToml, `map-peer-ips = true`) || !strings.Contains(exitToml, `conn-window = "16M"`) {
		t.Fatalf("expected quic look + udp transport + map-peer-ips + conn-window in exit.toml:\n%s", exitToml)
	}
	if strings.Contains(exitToml, "tcp-listen") || strings.Contains(exitToml, "tcp-cert") || strings.Contains(exitToml, "tcp-key") {
		t.Fatalf("retired tcp-listen/tcp-cert/tcp-key must be omitted in 313.05:\n%s", exitToml)
	}
}

func TestNormalizeTsubasaReassignsOutOfSubnetTunnelIP(t *testing.T) {
	inbound := &model.Inbound{
		Id:       106,
		Port:     11357,
		Protocol: model.Tsubasa,
		Enable:   true,
		Settings: `{
			"tunAddr": "10.9.1.1/24",
			"tunName": "tsub106",
			"clients": [
				{"email": "JPSB:11357-1.20", "password": "pw1", "enable": true, "tunnelIp": "10.9.0.2"}
			]
		}`,
	}
	if err := NormalizeTsubasaInboundSettings(inbound); err != nil {
		t.Fatalf("NormalizeTsubasaInboundSettings failed: %v", err)
	}
	var parsed TsubasaInboundSettings
	if err := json.Unmarshal([]byte(inbound.Settings), &parsed); err != nil {
		t.Fatalf("unmarshal settings: %v", err)
	}
	if len(parsed.Clients) != 1 || parsed.Clients[0].TunnelIP != "10.9.1.2" {
		t.Fatalf("expected stale 10.9.0.2 to be reassigned to 10.9.1.2, got %+v", parsed.Clients)
	}
	_, peersToml, active, err := buildTsubasaTOMLs(inbound, "/etc/tsubasa/xui/peers-106.toml")
	if err != nil || active != 1 || !strings.Contains(peersToml, `"10.9.1.2"`) {
		t.Fatalf("expected peers.toml to contain 10.9.1.2, got active=%d err=%v\n%s", active, err, peersToml)
	}
}

func TestAggregateClientTrafficDeltasMergesDuplicateEmails(t *testing.T) {
	traffics := []*xray.ClientTraffic{
		{Email: "LAX1:35961-12.22", Up: 0, Down: 0},               // Xray VLESS 0-byte entry
		{Email: "LAX1:15806-1.20", Up: 100, Down: 200},            // Tsubasa unique entry
		{Email: "LAX1:35961-12.22", Up: 10_000, Down: 500_000_000}, // Tsubasa shared-email 500MB entry
	}
	merged := aggregateClientTrafficDeltas(traffics)
	got := merged["LAX1:35961-12.22"]
	if got.Up != 10_000 || got.Down != 500_000_000 {
		t.Fatalf("expected merged shared-email traffic (10000 / 500000000), got %+v", got)
	}
	if merged["LAX1:15806-1.20"].Down != 200 {
		t.Fatalf("unexpected unique email traffic: %+v", merged["LAX1:15806-1.20"])
	}
}

func TestTsubasaMemoryEnv(t *testing.T) {
	const mib = 1024 * 1024
	if env := tsubasaMemoryEnv(455 * mib); len(env) != 2 || env[0] != "GOMEMLIMIT=48MiB" || env[1] != "GOGC=25" {
		t.Fatalf("512MB VPS memory env mismatch: %v", env)
	}
	if env := tsubasaMemoryEnv(964 * mib); len(env) != 2 || env[0] != "GOMEMLIMIT=128MiB" || env[1] != "GOGC=50" {
		t.Fatalf("1GB VPS memory env mismatch: %v", env)
	}
	if env := tsubasaMemoryEnv(2048 * mib); len(env) != 2 || env[0] != "GOMEMLIMIT=256MiB" {
		t.Fatalf("2GB VPS memory env mismatch: %v", env)
	}
	if env := tsubasaMemoryEnv(4096 * mib); len(env) != 1 || env[0] != "GOMEMLIMIT=512MiB" {
		t.Fatalf("4GB VPS memory env mismatch: %v", env)
	}
}
