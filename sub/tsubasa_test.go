package sub

import (
	"net/url"
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v2/database/model"
)

func TestGenTsubasaLink(t *testing.T) {
	inbound := &model.Inbound{
		Port:     15300,
		Protocol: model.Tsubasa,
		Remark:   "TsubasaNode",
		Settings: `{
			"tunAddr": "10.9.0.1/24",
			"fec": true,
			"obfs": true,
			"streams": true,
			"transport": "udp",
			"clients": [
				{"email": "Y3:15300-1.20", "password": "p@ss:word/1", "tunnelIp": "10.9.0.2", "enable": true, "subId": "sub123"}
			]
		}`,
	}

	subSvc := NewSubService(false, "-ieo")
	subSvc.address = "1.2.3.4"

	link := subSvc.getLink(inbound, "Y3:15300-1.20")
	if !strings.HasPrefix(link, "tsubasa://") || strings.Contains(link, "/?") {
		t.Fatalf("unexpected tsubasa:// link format: %q", link)
	}
	u, err := url.Parse(link)
	if err != nil {
		t.Fatalf("failed to parse tsubasa link %q: %v", link, err)
	}
	if u.User.Username() != "p@ss:word/1" {
		t.Fatalf("unexpected password: %q", u.User.Username())
	}
	if u.Hostname() != "1.2.3.4" || u.Port() != "15300" || u.Path != "" {
		t.Fatalf("unexpected host/port/path: host=%s path=%q", u.Host, u.Path)
	}
	q := u.Query()
	if q.Get("ip") != "10.9.0.2" || q.Get("fec") != "1" || q.Get("obfs") != "1" || q.Get("streams") != "1" {
		t.Fatalf("unexpected query params: %v", q)
	}
	if !strings.Contains(u.Fragment, "TsubasaNode") {
		t.Fatalf("unexpected fragment: %q", u.Fragment)
	}
}

func TestGenTsubasaDualStackAndPureTCPLinks(t *testing.T) {
	subSvc := NewSubService(false, "-ieo")
	subSvc.address = "jpsb.ssrr.today"

	dualInbound := &model.Inbound{
		Port:     11357,
		Protocol: model.Tsubasa,
		Remark:   "JPSB",
		Settings: `{
			"tunAddr": "10.9.1.1/24",
			"fec": true,
			"obfs": false,
			"look": "quic",
			"lookSite": "www.nintendo.co.jp:443",
			"streams": true,
			"transport": "udp",
			"tcpFallback": true,
			"clients": [
				{"email": "JPSB:11357-1.20", "password": "pw1", "tunnelIp": "10.9.1.2", "enable": true, "subId": "s1"}
			]
		}`,
	}
	links := subSvc.genTsubasaLinks(dualInbound, "JPSB:11357-1.20")
	if len(links) != 1 {
		t.Fatalf("expected 1 primary UDP link (no auto -TCP node), got %d: %v", len(links), links)
	}
	u0, _ := url.Parse(links[0])
	if u0.Query().Get("look") != "quic" || u0.Query().Get("hello") != "browser" || u0.Query().Get("sni") != "www.nintendo.co.jp" || u0.Query().Get("transport") != "" {
		t.Fatalf("unexpected primary UDP link: %s", links[0])
	}

	tcpInbound := &model.Inbound{
		Port:     11357,
		Protocol: model.Tsubasa,
		Remark:   "JPSB-TCP",
		Settings: `{
			"tunAddr": "10.9.1.1/24",
			"fec": true,
			"look": "quic",
			"lookSite": "www.nintendo.co.jp:443",
			"streams": true,
			"transport": "tcp",
			"clients": [
				{"email": "u1", "password": "pw1", "tunnelIp": "10.9.1.2", "enable": true}
			]
		}`,
	}
	tcpLinks := subSvc.genTsubasaLinks(tcpInbound, "u1")
	if len(tcpLinks) != 1 {
		t.Fatalf("expected 1 legacy tcp->faketcp-auto link, got %d: %v", len(tcpLinks), tcpLinks)
	}
	ut, _ := url.Parse(tcpLinks[0])
	if ut.Query().Get("transport") != "faketcp-auto" || ut.Query().Get("look") != "quic" || ut.Query().Get("hello") != "browser" {
		t.Fatalf("unexpected legacy tcp->faketcp-auto link: %s", tcpLinks[0])
	}
}
