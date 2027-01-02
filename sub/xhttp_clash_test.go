package sub

import (
	"testing"

	yaml "github.com/goccy/go-yaml"

	"github.com/mhsanaei/3x-ui/v2/database/model"
)

func TestClashVLESSXHTTPReality(t *testing.T) {
	inbound := &model.Inbound{
		Port:     22802,
		Protocol: model.VLESS,
		Remark:   "",
		Settings: `{
			"clients": [
				{"id": "20c5b950-54cb-4e96-8875-91090bb242b4", "email": "LAX1:22802-2.2", "enable": true, "subId": "LAX1-22802"}
			],
			"decryption": "none",
			"encryption": "none"
		}`,
		StreamSettings: `{
			"network": "xhttp",
			"security": "reality",
			"externalProxy": [],
			"realitySettings": {
				"serverNames": ["www.intel.com"],
				"shortIds": ["be8758f6f2", "73d4"],
				"settings": {
					"publicKey": "KK0EJYWGolH8tWDi_cxptquExGCPdv5d17FBLUCONBA",
					"fingerprint": "chrome",
					"spiderX": "/"
				}
			},
			"xhttpSettings": {
				"path": "/154j",
				"host": "lax1.vltoday.uk",
				"headers": {"X-Custom": "val", "Host": "ignored.example.com"},
				"scMaxBufferedPosts": 30,
				"scMaxEachPostBytes": "1000000",
				"scStreamUpServerSecs": "20-80",
				"noSSEHeader": false,
				"xPaddingBytes": "100-1000",
				"mode": "auto"
			}
		}`,
	}

	subSvc := NewSubService(false, "-ieo")
	clashSvc := NewSubClashService(subSvc)
	stream := clashSvc.streamData(inbound.StreamSettings)
	workInbound := *inbound
	workInbound.Listen = "lax1.vltoday.uk"

	proxy := clashSvc.buildProxy(&workInbound, model.Client{
		ID:    "20c5b950-54cb-4e96-8875-91090bb242b4",
		Email: "LAX1:22802-2.2",
	}, stream, "")
	if proxy == nil {
		t.Fatalf("expected non-nil Clash proxy for VLESS xhttp+reality")
	}

	if proxy["type"] != "vless" || proxy["network"] != "xhttp" || proxy["tls"] != true {
		t.Fatalf("unexpected basic fields: %#v", proxy)
	}
	if proxy["servername"] != "www.intel.com" || proxy["client-fingerprint"] != "chrome" {
		t.Fatalf("unexpected TLS/Reality fields: %#v", proxy)
	}
	if _, hasPacketEnc := proxy["packet-encoding"]; hasPacketEnc {
		t.Fatalf("did not expect packet-encoding when encryption=none: %#v", proxy)
	}
	if _, hasEnc := proxy["encryption"]; hasEnc {
		t.Fatalf("did not expect encryption field when encryption=none: %#v", proxy)
	}

	realityOpts, ok := proxy["reality-opts"].(map[string]any)
	if !ok || realityOpts["public-key"] != "KK0EJYWGolH8tWDi_cxptquExGCPdv5d17FBLUCONBA" || realityOpts["short-id"] != "be8758f6f2" || realityOpts["spider-x"] != "/" {
		t.Fatalf("unexpected reality-opts: %#v", proxy["reality-opts"])
	}

	xhttpOpts, ok := proxy["xhttp-opts"].(map[string]any)
	if !ok {
		t.Fatalf("expected xhttp-opts map, got %#v", proxy["xhttp-opts"])
	}
	if xhttpOpts["path"] != "/154j" || xhttpOpts["host"] != "lax1.vltoday.uk" || xhttpOpts["mode"] != "auto" {
		t.Fatalf("unexpected xhttp-opts core fields: %#v", xhttpOpts)
	}
	if xhttpOpts["x-padding-bytes"] != "100-1000" || xhttpOpts["sc-max-each-post-bytes"] != "1000000" {
		t.Fatalf("unexpected xhttp-opts padding/post fields: %#v", xhttpOpts)
	}
	headers, ok := xhttpOpts["headers"].(map[string]string)
	if !ok || headers["X-Custom"] != "val" || headers["Host"] != "" {
		t.Fatalf("unexpected xhttp-opts headers: %#v", xhttpOpts["headers"])
	}

	// Ensure marshals to valid YAML cleanly
	out, err := yaml.Marshal(ClashConfig{
		Port:        7890,
		SocksPort:   7891,
		AllowLan:    true,
		Mode:        "Rule",
		LogLevel:    "info",
		Proxies:     []map[string]any{proxy},
		ProxyGroups: buildDefaultClashProxyGroups(collectProxyNames([]map[string]any{proxy})),
	})
	if err != nil || len(out) == 0 {
		t.Fatalf("failed to marshal Clash YAML: %v", err)
	}
}

func TestClashVLESSXHTTPTLSAndEncryption(t *testing.T) {
	inbound := &model.Inbound{
		Port:     443,
		Protocol: model.VLESS,
		Remark:   "xhttp-tls",
		Settings: `{
			"clients": [{"id": "11111111-1111-1111-1111-111111111111", "email": "u1", "enable": true}],
			"encryption": "mlkem768x25519plus.native.0rtt.testkey"
		}`,
		StreamSettings: `{
			"network": "xhttp",
			"security": "tls",
			"tlsSettings": {
				"serverName": "cdn.example.com",
				"alpn": ["h2", "http/1.1"],
				"settings": {
					"fingerprint": "chrome",
					"allowInsecure": true
				}
			},
			"xhttpSettings": {
				"path": "/split",
				"host": "cdn.example.com",
				"mode": "packet-up",
				"noGRPCHeader": true
			}
		}`,
	}

	subSvc := NewSubService(false, "-ieo")
	clashSvc := NewSubClashService(subSvc)
	stream := clashSvc.streamData(inbound.StreamSettings)
	workInbound := *inbound
	workInbound.Listen = "cdn.example.com"

	proxy := clashSvc.buildProxy(&workInbound, model.Client{
		ID:    "11111111-1111-1111-1111-111111111111",
		Email: "u1",
	}, stream, "")
	if proxy == nil {
		t.Fatalf("expected non-nil Clash proxy for VLESS xhttp+tls")
	}
	if proxy["encryption"] != "mlkem768x25519plus.native.0rtt.testkey" {
		t.Fatalf("expected encryption to be exported, got %#v", proxy["encryption"])
	}
	if _, hasPacketEnc := proxy["packet-encoding"]; hasPacketEnc {
		t.Fatalf("encryption must not be written into packet-encoding: %#v", proxy)
	}
	if proxy["skip-cert-verify"] != true {
		t.Fatalf("expected skip-cert-verify=true, got %#v", proxy["skip-cert-verify"])
	}
	alpn, ok := proxy["alpn"].([]string)
	if !ok || len(alpn) != 2 || alpn[0] != "h2" || alpn[1] != "http/1.1" {
		t.Fatalf("unexpected alpn: %#v", proxy["alpn"])
	}
	xhttpOpts := proxy["xhttp-opts"].(map[string]any)
	if xhttpOpts["no-grpc-header"] != true || xhttpOpts["mode"] != "packet-up" {
		t.Fatalf("unexpected xhttp-opts: %#v", xhttpOpts)
	}
}

func TestClashNonVLESSXHTTPRejected(t *testing.T) {
	inbound := &model.Inbound{
		Port:     443,
		Protocol: model.VMESS,
		Remark:   "vmess-xhttp",
		Settings: `{"clients": [{"id": "11111111-1111-1111-1111-111111111111", "email": "u1"}]}`,
		StreamSettings: `{
			"network": "xhttp",
			"security": "tls",
			"xhttpSettings": {"path": "/x"}
		}`,
	}
	subSvc := NewSubService(false, "-ieo")
	clashSvc := NewSubClashService(subSvc)
	stream := clashSvc.streamData(inbound.StreamSettings)
	workInbound := *inbound
	workInbound.Listen = "example.com"

	if proxy := clashSvc.buildProxy(&workInbound, model.Client{ID: "11111111-1111-1111-1111-111111111111", Email: "u1"}, stream, ""); proxy != nil {
		t.Fatalf("expected nil Clash proxy for non-VLESS xhttp, got %#v", proxy)
	}
}
