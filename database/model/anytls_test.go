package model

import (
	"encoding/json"
	"testing"

	"github.com/xtls/xray-core/infra/conf"
)

func TestAnyTLSGenXrayInboundConfig(t *testing.T) {
	inbound := &Inbound{
		Listen:   "0.0.0.0",
		Port:     8443,
		Protocol: AnyTLS,
		Tag:      "inbound-8443",
		Settings: `{
			"clients": [
				{"email": "user1@example.com", "password": "secret1", "enable": true},
				{"email": "user2@example.com", "password": "secret2", "enable": false}
			],
			"paddingScheme": ["stop=8", "0=30-30"]
		}`,
		StreamSettings: `{
			"network": "tcp",
			"security": "tls"
		}`,
		Sniffing: `{"enabled": true, "destOverride": ["http", "tls"]}`,
	}

	cfg := inbound.GenXrayInboundConfig()
	if cfg.Protocol != "anytls" {
		t.Fatalf("expected protocol anytls, got %q", cfg.Protocol)
	}

	var parsedSettings map[string]any
	if err := json.Unmarshal(cfg.Settings, &parsedSettings); err != nil {
		t.Fatalf("failed to unmarshal generated settings: %v", err)
	}
	if _, hasClients := parsedSettings["clients"]; hasClients {
		t.Fatalf("expected clients key to be removed from Xray AnyTLS config")
	}
	users, ok := parsedSettings["users"].([]any)
	if !ok || len(users) != 1 {
		t.Fatalf("expected 1 active user in Xray AnyTLS config, got %#v", parsedSettings["users"])
	}
	u0 := users[0].(map[string]any)
	if u0["email"] != "user1@example.com" || u0["password"] != "secret1" {
		t.Fatalf("unexpected user fields: %#v", u0)
	}

	// Verify PhoenixNil/Xray-core conf.InboundDetourConfig can parse and build the config
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("failed to marshal InboundConfig: %v", err)
	}
	detour := new(conf.InboundDetourConfig)
	if err := json.Unmarshal(raw, detour); err != nil {
		t.Fatalf("Xray-core InboundDetourConfig unmarshal failed: %v", err)
	}
	if _, err := detour.Build(); err != nil {
		t.Fatalf("Xray-core InboundDetourConfig.Build() failed: %v", err)
	}
}
