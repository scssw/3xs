package xray

import (
	"os"
	"runtime"
	"strconv"
	"strings"
)

// readHostTotalMemBytes reads MemTotal from /proc/meminfo on Linux (0 if unavailable).
func readHostTotalMemBytes() uint64 {
	if runtime.GOOS != "linux" {
		return 0
	}
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "MemTotal:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				if kb, perr := strconv.ParseUint(fields[1], 10, 64); perr == nil {
					return kb * 1024
				}
			}
			break
		}
	}
	return 0
}

// xrayMemoryEnv returns an environment slice for launching xray-core with host-RAM-aware
// Go GC/memory limits. Any GOMEMLIMIT or GOGC already present in baseEnv is preserved so
// explicit user overrides (e.g. via /etc/default/x-ui) always take precedence.
func xrayMemoryEnv(totalMemBytes uint64, baseEnv []string) []string {
	if totalMemBytes == 0 {
		return nil
	}

	hasMemLimit := false
	hasGOGC := false
	for _, kv := range baseEnv {
		if strings.HasPrefix(kv, "GOMEMLIMIT=") {
			hasMemLimit = true
		} else if strings.HasPrefix(kv, "GOGC=") {
			hasGOGC = true
		}
	}
	if hasMemLimit && hasGOGC {
		return nil
	}

	const mib = 1024 * 1024
	var defaultMemLimit, defaultGOGC string
	switch {
	case totalMemBytes <= 700*mib:
		defaultMemLimit = "50MiB"
		defaultGOGC = "25"
	case totalMemBytes <= 1300*mib:
		defaultMemLimit = "128MiB"
		defaultGOGC = "40"
	case totalMemBytes <= 2600*mib:
		defaultMemLimit = "256MiB"
		defaultGOGC = "60"
	default:
		defaultMemLimit = "512MiB"
	}

	var extras []string
	if !hasMemLimit && defaultMemLimit != "" {
		extras = append(extras, "GOMEMLIMIT="+defaultMemLimit)
	}
	if !hasGOGC && defaultGOGC != "" {
		extras = append(extras, "GOGC="+defaultGOGC)
	}
	if len(extras) == 0 {
		return nil
	}

	out := make([]string, 0, len(baseEnv)+len(extras))
	out = append(out, baseEnv...)
	out = append(out, extras...)
	return out
}
