package sub

import (
	"fmt"
	"strings"

	"github.com/goccy/go-json"
	yaml "github.com/goccy/go-yaml"

	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/logger"
	"github.com/mhsanaei/3x-ui/v2/web/service"
	"github.com/mhsanaei/3x-ui/v2/xray"
)

type SubClashService struct {
	inboundService service.InboundService
	SubService     *SubService
}

type ClashConfig struct {
	Port          int                       `yaml:"port"`
	SocksPort     int                       `yaml:"socks-port"`
	AllowLan      bool                      `yaml:"allow-lan"`
	Mode          string                    `yaml:"mode"`
	LogLevel      string                    `yaml:"log-level"`
	Proxies       []map[string]any          `yaml:"proxies"`
	ProxyGroups   []map[string]any          `yaml:"proxy-groups"`
	RuleProviders map[string]map[string]any `yaml:"rule-providers"`
	Rules         []string                  `yaml:"rules"`
}

func NewSubClashService(subService *SubService) *SubClashService {
	return &SubClashService{SubService: subService}
}

const (
	clashGroupProxy     = "🔰 节点选择"
	clashGroupMedia     = "🌍 国外媒体"
	clashGroupTelegram  = "📲 电报信息"
	clashGroupMicrosoft = "Ⓜ️ 微软服务"
	clashGroupApple     = "🍎 苹果服务"
	clashGroupDirect    = "🎯 全球直连"
	clashGroupReject    = "🛑 全球拦截"
	clashGroupFallback  = "🐟 漏网之鱼"
)

func (s *SubClashService) GetClash(subId string, host string) (string, string, error) {
	s.SubService.address = host
	inbounds, err := s.SubService.getInboundsBySubId(subId)
	if err != nil || len(inbounds) == 0 {
		return "", "", err
	}

	var traffic xray.ClientTraffic
	var clientTraffics []xray.ClientTraffic
	var proxies []map[string]any

	seenEmails := make(map[string]bool)
	for _, inbound := range inbounds {
		clients, err := s.inboundService.GetClients(inbound)
		if err != nil {
			logger.Error("SubClashService - GetClients: Unable to get clients from inbound")
		}
		if clients == nil {
			continue
		}
		if len(inbound.Listen) > 0 && inbound.Listen[0] == '@' {
			listen, port, streamSettings, err := s.SubService.getFallbackMaster(inbound.Listen, inbound.StreamSettings)
			if err == nil {
				inbound.Listen = listen
				inbound.Port = port
				inbound.StreamSettings = streamSettings
			}
		}
		for _, client := range clients {
			if client.SubID == subId {
				if !seenEmails[client.Email] {
					seenEmails[client.Email] = true
					ct := s.SubService.getClientTraffics(inbound.ClientStats, client.Email)
					if ct.Email == "" || (ct.Total == 0 && ct.ExpiryTime == 0 && (client.TotalGB > 0 || client.ExpiryTime > 0)) {
						ct.Email = client.Email
						tot := client.TotalGB
						if tot > 0 && tot < 1024*1024 {
							tot = tot * 1024 * 1024 * 1024
						}
						if ct.Total == 0 {
							ct.Total = tot
						}
						if ct.ExpiryTime == 0 {
							ct.ExpiryTime = client.ExpiryTime
						}
						ct.Enable = client.Enable
					}
					clientTraffics = append(clientTraffics, ct)
				}
				proxies = append(proxies, s.getProxies(inbound, client, host)...)
			}
		}
	}

	if len(proxies) == 0 {
		return "", "", nil
	}

	for index, clientTraffic := range clientTraffics {
		if index == 0 {
			traffic.Up = clientTraffic.Up
			traffic.Down = clientTraffic.Down
			traffic.Total = clientTraffic.Total
			if clientTraffic.ExpiryTime > 0 {
				traffic.ExpiryTime = clientTraffic.ExpiryTime
			}
		} else {
			traffic.Up += clientTraffic.Up
			traffic.Down += clientTraffic.Down
			if traffic.Total == 0 || clientTraffic.Total == 0 {
				traffic.Total = 0
			} else {
				traffic.Total += clientTraffic.Total
			}
			if clientTraffic.ExpiryTime != traffic.ExpiryTime {
				traffic.ExpiryTime = 0
			}
		}
	}

	proxyNames := collectProxyNames(proxies)

	config := ClashConfig{
		Port:          7890,
		SocksPort:     7891,
		AllowLan:      true,
		Mode:          "Rule",
		LogLevel:      "info",
		Proxies:       proxies,
		ProxyGroups:   buildDefaultClashProxyGroups(proxyNames),
		RuleProviders: buildDefaultClashRuleProviders(),
		Rules:         buildDefaultClashRules(),
	}

	finalYAML, err := yaml.Marshal(config)
	if err != nil {
		return "", "", err
	}

	header := fmt.Sprintf("upload=%d; download=%d; total=%d; expire=%d", traffic.Up, traffic.Down, traffic.Total, traffic.ExpiryTime/1000)
	return string(finalYAML), header, nil
}

func collectProxyNames(proxies []map[string]any) []string {
	proxyNames := make([]string, 0, len(proxies))
	seen := make(map[string]struct{}, len(proxies))
	for _, proxy := range proxies {
		name, ok := proxy["name"].(string)
		if !ok || name == "" {
			continue
		}
		if _, exists := seen[name]; exists {
			continue
		}
		proxyNames = append(proxyNames, name)
		seen[name] = struct{}{}
	}
	return proxyNames
}

func buildDefaultClashProxyGroups(proxyNames []string) []map[string]any {
	proxyWithDirect := append([]string{}, proxyNames...)
	proxyWithDirect = append(proxyWithDirect, clashGroupDirect)

	chainViaProxy := append([]string{clashGroupProxy}, proxyNames...)
	directThenProxy := []string{clashGroupDirect, clashGroupProxy}

	return []map[string]any{
		{
			"name":    clashGroupProxy,
			"type":    "select",
			"proxies": proxyWithDirect,
		},
		{
			"name":    clashGroupMedia,
			"type":    "select",
			"proxies": chainViaProxy,
		},
		{
			"name":    clashGroupTelegram,
			"type":    "select",
			"proxies": chainViaProxy,
		},
		{
			"name":    clashGroupMicrosoft,
			"type":    "select",
			"proxies": directThenProxy,
		},
		{
			"name":    clashGroupApple,
			"type":    "select",
			"proxies": directThenProxy,
		},
		{
			"name":    clashGroupDirect,
			"type":    "select",
			"proxies": []string{"DIRECT"},
		},
		{
			"name":    clashGroupReject,
			"type":    "select",
			"proxies": []string{"REJECT", "DIRECT"},
		},
		{
			"name":    clashGroupFallback,
			"type":    "select",
			"proxies": []string{clashGroupProxy, clashGroupDirect},
		},
	}
}

func buildDefaultClashRuleProviders() map[string]map[string]any {
	const baseURL = "https://raw.githubusercontent.com/ACL4SSR/ACL4SSR/master/Clash/Providers/"
	provider := func(name string, behavior string) map[string]any {
		return map[string]any{
			"type":     "http",
			"behavior": behavior,
			"url":      baseURL + name + ".yaml",
			"path":     "./ruleset/" + name + ".yaml",
			"interval": 86400,
		}
	}

	return map[string]map[string]any{
		"Reject":      provider("Reject", "domain"),
		"BanAD":       provider("BanAD", "domain"),
		"Apple":       provider("Apple", "domain"),
		"Microsoft":   provider("Microsoft", "domain"),
		"Telegram":    provider("Telegram", "classical"),
		"ProxyMedia":  provider("ProxyMedia", "classical"),
		"ChinaDomain": provider("ChinaDomain", "domain"),
		"ChinaIp":     provider("ChinaIp", "ipcidr"),
	}
}

func buildDefaultClashRules() []string {
	return []string{
		"DOMAIN-SUFFIX,linkedin.com," + clashGroupProxy,
		"DOMAIN-SUFFIX,licdn.com," + clashGroupProxy,
		"RULE-SET,Reject," + clashGroupReject,
		"RULE-SET,BanAD," + clashGroupReject,
		"RULE-SET,Telegram," + clashGroupTelegram,
		"RULE-SET,ProxyMedia," + clashGroupMedia,
		"RULE-SET,Apple," + clashGroupApple,
		"RULE-SET,Microsoft," + clashGroupMicrosoft,
		"RULE-SET,ChinaDomain," + clashGroupDirect,
		"RULE-SET,ChinaIp," + clashGroupDirect,
		"GEOIP,CN," + clashGroupDirect,
		"MATCH," + clashGroupFallback,
	}
}

func (s *SubClashService) getProxies(inbound *model.Inbound, client model.Client, host string) []map[string]any {
	stream := s.streamData(inbound.StreamSettings)
	boundAddress := s.SubService.getBoundAddress()
	externalProxies, ok := stream["externalProxy"].([]any)
	if !ok || len(externalProxies) == 0 {
		dest := host
		if boundAddress != "" {
			dest = boundAddress
		}
		externalProxies = []any{map[string]any{
			"forceTls": "same",
			"dest":     dest,
			"port":     float64(inbound.Port),
			"remark":   "",
		}}
	}
	delete(stream, "externalProxy")

	proxies := make([]map[string]any, 0, len(externalProxies))
	for _, ep := range externalProxies {
		extPrxy := ep.(map[string]any)
		workingInbound := *inbound
		workingInbound.Listen = extPrxy["dest"].(string)
		if boundAddress != "" {
			workingInbound.Listen = boundAddress
		}
		workingInbound.Port = int(extPrxy["port"].(float64))
		workingStream := cloneMap(stream)

		switch extPrxy["forceTls"].(string) {
		case "tls":
			if workingStream["security"] != "tls" {
				workingStream["security"] = "tls"
				workingStream["tlsSettings"] = map[string]any{}
			}
		case "none":
			if workingStream["security"] != "none" {
				workingStream["security"] = "none"
				delete(workingStream, "tlsSettings")
				delete(workingStream, "realitySettings")
			}
		}

		proxy := s.buildProxy(&workingInbound, client, workingStream, extPrxy["remark"].(string))
		if len(proxy) > 0 {
			proxies = append(proxies, proxy)
		}
	}
	return proxies
}

func (s *SubClashService) buildProxy(inbound *model.Inbound, client model.Client, stream map[string]any, extraRemark string) map[string]any {
	if model.IsHysteria(inbound.Protocol) {
		return s.buildHysteriaProxy(inbound, client, extraRemark)
	}

	proxy := map[string]any{
		"name":   s.SubService.genRemark(inbound, client.Email, extraRemark),
		"server": inbound.Listen,
		"port":   inbound.Port,
		"udp":    true,
	}

	network, _ := stream["network"].(string)
	if !s.applyTransport(proxy, inbound.Protocol, network, stream) {
		return nil
	}

	switch inbound.Protocol {
	case model.VMESS:
		proxy["type"] = "vmess"
		proxy["uuid"] = client.ID
		proxy["alterId"] = 0
		cipher := client.Security
		if cipher == "" {
			cipher = "auto"
		}
		proxy["cipher"] = cipher
	case model.VLESS:
		proxy["type"] = "vless"
		proxy["uuid"] = client.ID
		if client.Flow != "" && network == "tcp" {
			proxy["flow"] = client.Flow
		}
		var inboundSettings map[string]any
		json.Unmarshal([]byte(inbound.Settings), &inboundSettings)
		if encryption, ok := inboundSettings["encryption"].(string); ok && encryption != "" && encryption != "none" {
			proxy["encryption"] = encryption
		}
	case model.Trojan:
		proxy["type"] = "trojan"
		proxy["password"] = client.Password
	case model.AnyTLS:
		proxy["type"] = "anytls"
		proxy["password"] = client.Password
		delete(proxy, "network")
	case model.Shadowsocks:
		proxy["type"] = "ss"
		proxy["password"] = client.Password
		var inboundSettings map[string]any
		json.Unmarshal([]byte(inbound.Settings), &inboundSettings)
		method, _ := inboundSettings["method"].(string)
		if method == "" {
			return nil
		}
		proxy["cipher"] = method
		if strings.HasPrefix(method, "2022") {
			if serverPassword, ok := inboundSettings["password"].(string); ok && serverPassword != "" {
				proxy["password"] = fmt.Sprintf("%s:%s", serverPassword, client.Password)
			}
		}
	default:
		return nil
	}

	security, _ := stream["security"].(string)
	if !s.applySecurity(proxy, security, stream) {
		return nil
	}

	return proxy
}

func (s *SubClashService) buildHysteriaProxy(inbound *model.Inbound, client model.Client, extraRemark string) map[string]any {
	var inboundSettings map[string]any
	_ = json.Unmarshal([]byte(inbound.Settings), &inboundSettings)

	proxyType := "hysteria2"
	authKey := "password"
	if v, ok := inboundSettings["version"].(float64); ok && int(v) == 1 {
		proxyType = "hysteria"
		authKey = "auth-str"
	}

	proxy := map[string]any{
		"name":   s.SubService.genRemark(inbound, client.Email, extraRemark),
		"type":   proxyType,
		"server": inbound.Listen,
		"port":   inbound.Port,
		"udp":    true,
		authKey:  client.Auth,
	}

	var rawStream map[string]any
	_ = json.Unmarshal([]byte(inbound.StreamSettings), &rawStream)
	if tlsSettings, ok := rawStream["tlsSettings"].(map[string]any); ok {
		if serverName, ok := tlsSettings["serverName"].(string); ok && serverName != "" {
			proxy["sni"] = serverName
		}
		if alpnList, ok := tlsSettings["alpn"].([]any); ok && len(alpnList) > 0 {
			out := make([]string, 0, len(alpnList))
			for _, a := range alpnList {
				if s, ok := a.(string); ok && s != "" {
					out = append(out, s)
				}
			}
			if len(out) > 0 {
				proxy["alpn"] = out
			}
		}
		if inner, ok := tlsSettings["settings"].(map[string]any); ok {
			if insecure, ok := inner["allowInsecure"].(bool); ok && insecure {
				proxy["skip-cert-verify"] = true
			}
			if fp, ok := inner["fingerprint"].(string); ok && fp != "" {
				proxy["client-fingerprint"] = fp
			}
		}
	}

	if finalmask, ok := rawStream["finalmask"].(map[string]any); ok {
		if udpMasks, ok := finalmask["udp"].([]any); ok {
			for _, rawMask := range udpMasks {
				mask, _ := rawMask.(map[string]any)
				if mask == nil {
					continue
				}
				maskType, _ := mask["type"].(string)
				settings, _ := mask["settings"].(map[string]any)
				password, _ := settings["password"].(string)
				if maskType == "salamander" && password != "" {
					proxy["obfs"] = "salamander"
					proxy["obfs-password"] = password
					break
				}
			}
		}
	}

	return proxy
}

func (s *SubClashService) applyTransport(proxy map[string]any, protocol model.Protocol, network string, stream map[string]any) bool {
	switch network {
	case "", "tcp":
		proxy["network"] = "tcp"
		tcp, _ := stream["tcpSettings"].(map[string]any)
		if tcp != nil {
			header, _ := tcp["header"].(map[string]any)
			if header != nil {
				typeStr, _ := header["type"].(string)
				if typeStr != "" && typeStr != "none" {
					return false
				}
			}
		}
		return true
	case "ws":
		proxy["network"] = "ws"
		ws, _ := stream["wsSettings"].(map[string]any)
		wsOpts := map[string]any{}
		if ws != nil {
			if path, ok := ws["path"].(string); ok && path != "" {
				wsOpts["path"] = path
			}
			host := ""
			if v, ok := ws["host"].(string); ok && v != "" {
				host = v
			} else if headers, ok := ws["headers"].(map[string]any); ok {
				host = searchHost(headers)
			}
			if host != "" {
				wsOpts["headers"] = map[string]any{"Host": host}
			}
		}
		if len(wsOpts) > 0 {
			proxy["ws-opts"] = wsOpts
		}
		return true
	case "grpc":
		proxy["network"] = "grpc"
		grpc, _ := stream["grpcSettings"].(map[string]any)
		grpcOpts := map[string]any{}
		if grpc != nil {
			if serviceName, ok := grpc["serviceName"].(string); ok && serviceName != "" {
				grpcOpts["grpc-service-name"] = serviceName
			}
		}
		if len(grpcOpts) > 0 {
			proxy["grpc-opts"] = grpcOpts
		}
		return true
	case "xhttp":
		if protocol != model.VLESS {
			return false
		}
		proxy["network"] = "xhttp"
		xhttp, _ := stream["xhttpSettings"].(map[string]any)
		xhttpOpts := map[string]any{}
		if xhttp != nil {
			if path, ok := xhttp["path"].(string); ok && path != "" {
				xhttpOpts["path"] = path
			}
			host := ""
			if v, ok := xhttp["host"].(string); ok && v != "" {
				host = v
			} else if headers, ok := xhttp["headers"].(map[string]any); ok {
				host = searchHost(headers)
			}
			if host != "" {
				xhttpOpts["host"] = host
			}
			if mode, ok := xhttp["mode"].(string); ok && mode != "" {
				xhttpOpts["mode"] = mode
			}
			if rawHeaders, ok := xhttp["headers"].(map[string]any); ok && len(rawHeaders) > 0 {
				headers := make(map[string]string, len(rawHeaders))
				for k, v := range rawHeaders {
					if strings.EqualFold(k, "Host") {
						continue
					}
					if sVal, ok := v.(string); ok && sVal != "" {
						headers[k] = sVal
					}
				}
				if len(headers) > 0 {
					xhttpOpts["headers"] = headers
				}
			}
			if noGRPCHeader, ok := xhttp["noGRPCHeader"].(bool); ok && noGRPCHeader {
				xhttpOpts["no-grpc-header"] = true
			}
			if xPaddingBytes := formatXHTTPStringOption(xhttp["xPaddingBytes"]); xPaddingBytes != "" {
				xhttpOpts["x-padding-bytes"] = xPaddingBytes
			}
			if scMaxEachPostBytes := formatXHTTPStringOption(xhttp["scMaxEachPostBytes"]); scMaxEachPostBytes != "" {
				xhttpOpts["sc-max-each-post-bytes"] = scMaxEachPostBytes
			}
			if scMinPostsIntervalMs := formatXHTTPStringOption(xhttp["scMinPostsIntervalMs"]); scMinPostsIntervalMs != "" {
				xhttpOpts["sc-min-posts-interval-ms"] = scMinPostsIntervalMs
			}
		}
		if len(xhttpOpts) > 0 {
			proxy["xhttp-opts"] = xhttpOpts
		}
		return true
	default:
		return false
	}
}

func formatXHTTPStringOption(v any) string {
	switch val := v.(type) {
	case string:
		return strings.TrimSpace(val)
	case float64:
		if val > 0 {
			return fmt.Sprintf("%.0f", val)
		}
	case int:
		if val > 0 {
			return fmt.Sprintf("%d", val)
		}
	}
	return ""
}

func (s *SubClashService) applySecurity(proxy map[string]any, security string, stream map[string]any) bool {
	switch security {
	case "", "none":
		proxy["tls"] = false
		return true
	case "tls":
		proxy["tls"] = true
		tlsSettings, _ := stream["tlsSettings"].(map[string]any)
		if tlsSettings != nil {
			if serverName, ok := tlsSettings["serverName"].(string); ok && serverName != "" {
				proxy["servername"] = serverName
				switch proxy["type"] {
				case "trojan", "anytls":
					proxy["sni"] = serverName
				}
			}
			if fingerprint, ok := tlsSettings["fingerprint"].(string); ok && fingerprint != "" {
				proxy["client-fingerprint"] = fingerprint
			}
			if alpnList, ok := tlsSettings["alpn"].([]any); ok && len(alpnList) > 0 {
				out := make([]string, 0, len(alpnList))
				for _, a := range alpnList {
					if alpnStr, ok := a.(string); ok && alpnStr != "" {
						out = append(out, alpnStr)
					}
				}
				if len(out) > 0 {
					proxy["alpn"] = out
				}
			}
			if insecure, ok := tlsSettings["allowInsecure"].(bool); ok && insecure {
				proxy["skip-cert-verify"] = true
			}
		}
		return true
	case "reality":
		proxy["tls"] = true
		realitySettings, _ := stream["realitySettings"].(map[string]any)
		if realitySettings == nil {
			return false
		}
		if serverName, ok := realitySettings["serverName"].(string); ok && serverName != "" {
			proxy["servername"] = serverName
		}
		realityOpts := map[string]any{}
		if publicKey, ok := realitySettings["publicKey"].(string); ok && publicKey != "" {
			realityOpts["public-key"] = publicKey
		}
		if shortID, ok := realitySettings["shortId"].(string); ok && shortID != "" {
			realityOpts["short-id"] = shortID
		}
		if spiderX, ok := realitySettings["spiderX"].(string); ok && spiderX != "" {
			realityOpts["spider-x"] = spiderX
		}
		if len(realityOpts) > 0 {
			proxy["reality-opts"] = realityOpts
		}
		if fingerprint, ok := realitySettings["fingerprint"].(string); ok && fingerprint != "" {
			proxy["client-fingerprint"] = fingerprint
		}
		return true
	default:
		return false
	}
}

func (s *SubClashService) streamData(stream string) map[string]any {
	var streamSettings map[string]any
	json.Unmarshal([]byte(stream), &streamSettings)
	security, _ := streamSettings["security"].(string)
	switch security {
	case "tls":
		if tlsSettings, ok := streamSettings["tlsSettings"].(map[string]any); ok {
			streamSettings["tlsSettings"] = s.tlsData(tlsSettings)
		}
	case "reality":
		if realitySettings, ok := streamSettings["realitySettings"].(map[string]any); ok {
			streamSettings["realitySettings"] = s.realityData(realitySettings)
		}
	}
	delete(streamSettings, "sockopt")
	return streamSettings
}

func (s *SubClashService) tlsData(tData map[string]any) map[string]any {
	tlsData := make(map[string]any, 1)
	tlsClientSettings, _ := tData["settings"].(map[string]any)
	tlsData["serverName"] = tData["serverName"]
	tlsData["alpn"] = tData["alpn"]
	if fingerprint, ok := tlsClientSettings["fingerprint"].(string); ok {
		tlsData["fingerprint"] = fingerprint
	}
	if insecure, ok := tlsClientSettings["allowInsecure"].(bool); ok && insecure {
		tlsData["allowInsecure"] = true
	}
	return tlsData
}

func (s *SubClashService) realityData(rData map[string]any) map[string]any {
	rDataOut := make(map[string]any, 1)
	realityClientSettings, _ := rData["settings"].(map[string]any)
	if publicKey, ok := realityClientSettings["publicKey"].(string); ok {
		rDataOut["publicKey"] = publicKey
	}
	if fingerprint, ok := realityClientSettings["fingerprint"].(string); ok {
		rDataOut["fingerprint"] = fingerprint
	}
	if serverNames, ok := rData["serverNames"].([]any); ok && len(serverNames) > 0 {
		rDataOut["serverName"] = fmt.Sprint(serverNames[0])
	}
	if shortIDs, ok := rData["shortIds"].([]any); ok && len(shortIDs) > 0 {
		rDataOut["shortId"] = fmt.Sprint(shortIDs[0])
	}
	if spiderX, ok := realityClientSettings["spiderX"].(string); ok && spiderX != "" {
		rDataOut["spiderX"] = spiderX
	}
	return rDataOut
}

func cloneMap(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	dst := make(map[string]any, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}
