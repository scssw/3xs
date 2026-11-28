package sub

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v2/database/model"
)

func TestGenAnyTLSLinkAndSubs(t *testing.T) {
	inbound := &model.Inbound{
		Port:     8443,
		Protocol: model.AnyTLS,
		Remark:   "AnyNode",
		Settings: `{
			"clients": [
				{"email": "alice", "password": "p@ss:word/1", "enable": true}
			]
		}`,
		StreamSettings: `{
			"network": "tcp",
			"security": "tls",
			"tlsSettings": {
				"serverName": "example.com",
				"alpn": ["h2", "http/1.1"],
				"settings": {
					"fingerprint": "chrome",
					"allowInsecure": true
				}
			}
		}`,
	}

	subSvc := NewSubService(false, "-ieo")
	subSvc.address = "1.2.3.4"

	link := subSvc.getLink(inbound, "alice")
	if !strings.HasPrefix(link, "anytls://") || strings.Contains(link, "/?") {
		t.Fatalf("unexpected anytls:// link format: %q", link)
	}
	u, err := url.Parse(link)
	if err != nil {
		t.Fatalf("failed to parse anytls link %q: %v", link, err)
	}
	if u.User.Username() != "p@ss:word/1" {
		t.Fatalf("unexpected password in URL: %q", u.User.Username())
	}
	if u.Hostname() != "1.2.3.4" || u.Port() != "8443" || u.Path != "" {
		t.Fatalf("unexpected host/port/path: host=%s path=%q", u.Host, u.Path)
	}
	q := u.Query()
	if q.Get("security") != "tls" || q.Get("sni") != "example.com" || q.Get("fp") != "chrome" || q.Get("alpn") != "h2,http/1.1" || q.Get("insecure") != "1" {
		t.Fatalf("unexpected query params: %v", q)
	}

	// Clash proxy generation
	clashSvc := NewSubClashService(subSvc)
	stream := clashSvc.streamData(inbound.StreamSettings)
	workInbound := *inbound
	workInbound.Listen = "1.2.3.4"
	proxy := clashSvc.buildProxy(&workInbound, model.Client{Email: "alice", Password: "p@ss:word/1"}, stream, "")
	if proxy["type"] != "anytls" || proxy["password"] != "p@ss:word/1" || proxy["sni"] != "example.com" || proxy["skip-cert-verify"] != true || proxy["client-fingerprint"] != "chrome" {
		t.Fatalf("unexpected clash proxy: %#v", proxy)
	}

	// Xray JSON outbound generation
	jsonSvc := &SubJsonService{SubService: subSvc}
	rawOut := jsonSvc.genAnyTLS(&workInbound, []byte(`{"network":"tcp","security":"tls"}`), model.Client{Email: "alice", Password: "p@ss:word/1"})
	var outMap map[string]any
	if err := json.Unmarshal(rawOut, &outMap); err != nil {
		t.Fatalf("failed to unmarshal anytls outbound json: %v", err)
	}
	if outMap["protocol"] != "anytls" {
		t.Fatalf("expected protocol anytls in json outbound, got %#v", outMap["protocol"])
	}
}
