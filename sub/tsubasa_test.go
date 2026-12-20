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
