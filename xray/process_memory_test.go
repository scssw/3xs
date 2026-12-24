package xray

import (
	"slices"
	"testing"
)

func TestXrayMemoryEnv(t *testing.T) {
	const mib = 1024 * 1024
	base := []string{"PATH=/usr/bin", "XRAY_VMESS_AEAD_FORCED=false"}

	// 512MB VPS (~455 MiB usable)
	env512 := xrayMemoryEnv(455*mib, base)
	if !slices.Contains(env512, "GOMEMLIMIT=50MiB") || !slices.Contains(env512, "GOGC=25") {
		t.Fatalf("512MB VPS env mismatch: %v", env512)
	}

	// 1GB VPS (~964 MiB usable)
	env1G := xrayMemoryEnv(964*mib, base)
	if !slices.Contains(env1G, "GOMEMLIMIT=128MiB") || !slices.Contains(env1G, "GOGC=40") {
		t.Fatalf("1GB VPS env mismatch: %v", env1G)
	}

	// 2GB VPS
	env2G := xrayMemoryEnv(2048*mib, base)
	if !slices.Contains(env2G, "GOMEMLIMIT=256MiB") || !slices.Contains(env2G, "GOGC=60") {
		t.Fatalf("2GB VPS env mismatch: %v", env2G)
	}

	// 4GB+ VPS (keep default GOGC)
	env4G := xrayMemoryEnv(4096*mib, base)
	if !slices.Contains(env4G, "GOMEMLIMIT=512MiB") {
		t.Fatalf("4GB VPS env mismatch: %v", env4G)
	}
	for _, kv := range env4G {
		if len(kv) >= 5 && kv[:5] == "GOGC=" {
			t.Fatalf("4GB VPS should not override GOGC: %v", env4G)
		}
	}

	// Respect explicit user overrides
	customBase := []string{"GOMEMLIMIT=80MiB", "GOGC=35"}
	if envCustom := xrayMemoryEnv(455*mib, customBase); envCustom != nil {
		t.Fatalf("expected nil when both overrides present, got %v", envCustom)
	}

	partialBase := []string{"GOMEMLIMIT=70MiB"}
	envPartial := xrayMemoryEnv(455*mib, partialBase)
	if !slices.Contains(envPartial, "GOMEMLIMIT=70MiB") || slices.Contains(envPartial, "GOMEMLIMIT=50MiB") || !slices.Contains(envPartial, "GOGC=25") {
		t.Fatalf("expected partial override to preserve GOMEMLIMIT and fill GOGC, got %v", envPartial)
	}
}
