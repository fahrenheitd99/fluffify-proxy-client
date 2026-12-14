package generator

import (
	"encoding/json"
	"strings"
	"testing"

	"xray-tui/internal/config"
)

func proxyTestStore() *config.Store {
	return &config.Store{
		Settings: config.Settings{
			Listen:    "127.0.0.1",
			SocksPort: 10808,
			Mode:      config.ModeProxy,
			LogLevel:  "warning",
		},
	}
}

// Изолированный профиль: конфиг собирается только из серверов и правил
// профиля; глобальные серверы/правила не попадают; серверы, на которые
// ссылаются правила, становятся отдельными outbound-ами "sv:<id>".
func TestBuildForProxyProfileIsolation(t *testing.T) {
	pp := &config.ProxyProfile{
		ID:               "pp1",
		Name:             "Изолированный",
		SelectedServerID: "s2", // устаревшее поле — генератор его игнорирует

		Rules: []config.RoutingRule{
			{ID: "r1", Name: "ru", Enabled: true, Domains: []string{"geosite:ru"}, Outbound: "sv:s2"},
			{ID: "r4", Name: "ghost", Enabled: true, Domains: []string{"example.net"}, Outbound: "sv:nope"},
			{ID: "r5", Name: "legacy", Enabled: true, Domains: []string{"example.org"}, Outbound: "proxy"},
			{ID: "r2", Name: "ads", Enabled: true, Domains: []string{"geosite:ads"}, Outbound: "block"},
			{ID: "r3", Name: "lan", Enabled: true, IPs: []string{"192.168.0.0/16"}, Outbound: "direct"},
		},
		Servers: []config.Profile{
			{ID: "s1", Name: "Основной", Type: config.ProfileTypeURI,
				URI: "vless://uuid-main@example.com:443?type=tcp&security=tls#main"},
			{ID: "s2", Name: "Второй", Type: config.ProfileTypeURI,
				URI: "vless://uuid-second@example.org:443?type=ws&security=tls#second"},
		},
	}
	res, err := BuildProfileConfig(proxyTestStore(), pp)
	if err != nil {
		t.Fatalf("build: %v", err)
	}

	var doc map[string]any
	if err := json.Unmarshal(res.Config, &doc); err != nil {
		t.Fatalf("json: %v", err)
	}

	obs, _ := doc["outbounds"].([]any)
	tags := map[string]bool{}
	for _, ob := range obs {
		if m, ok := ob.(map[string]any); ok {
			if tg, _ := m["tag"].(string); tg != "" {
				tags[tg] = true
			}
		}
	}
	// Каждый сервер — свой аутбаунд rule-N в порядке списка; «основного»
	// сервера нет: первым стоит rule-1 (Servers[0]) независимо от
	// SelectedServerID.
	if !tags["rule-1"] || !tags["rule-2"] || !tags["direct"] || !tags["block"] {
		t.Fatalf("нет ожидаемых аутбаундов: %v", tags)
	}
	first, _ := obs[0].(map[string]any)
	if tg, _ := first["tag"].(string); tg != "rule-1" {
		t.Fatalf("первым должен быть rule-1 (Servers[0]), получили %v", tg)
	}

	rt, _ := doc["routing"].(map[string]any)
	if rt == nil {
		t.Fatalf("routing не создан")
	}
	rulesJSON, _ := json.Marshal(rt["rules"])
	rs := string(rulesJSON)
	if !strings.Contains(rs, `"outboundTag":"rule-2"`) {
		t.Fatalf("правило не ссылается на сервер профиля: %s", rs)
	}
	if !strings.Contains(rs, `"outboundTag":"block"`) || !strings.Contains(rs, `"outboundTag":"direct"`) {
		t.Fatalf("direct/block потерялись: %s", rs)
	}
	// Осиротевшая ссылка (sv:nope) и мусорный тег ("proxy") в конфиг не
	// попадают: правило перенаправляется только туда, куда задал юзер.
	if strings.Contains(rs, "example.net") || strings.Contains(rs, `"outboundTag":"proxy"`) {
		t.Fatalf("осиротевшие/мусорные правила просочились: %s", rs)
	}

	// Глобальные серверы не должны просочиться: у основного нет sv:-дубля.
	for _, ob := range obs {
		m, _ := ob.(map[string]any)
		if tg, _ := m["tag"].(string); tg == "sv:s1" || tg == "sv:s2" {
			t.Fatalf("сервер дублируется как alias: %s", tg)
		}
	}
}

// Выключенный профиль правил: routing не собирается, сервер — один.
func TestBuildForProxyProfileRoutingOff(t *testing.T) {
	pp := &config.ProxyProfile{
		ID: "pp2", Name: "Без правил",
		Servers: []config.Profile{
			{ID: "s1", Name: "Один", Type: config.ProfileTypeURI,
				URI: "vless://u@h:1?type=tcp&security=tls#one"},
		},
	}
	res, err := BuildProfileConfig(proxyTestStore(), pp)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	var doc map[string]any
	if json.Unmarshal(res.Config, &doc) != nil {
		t.Fatalf("json")
	}
	if _, ok := doc["routing"]; ok {
		t.Fatalf("routing не должен присутствовать при выключенных правилах")
	}
}

// Профиль без серверов — понятная ошибка, а не паника.
func TestBuildForProxyProfileEmpty(t *testing.T) {
	if _, err := BuildProfileConfig(proxyTestStore(), &config.ProxyProfile{ID: "pp3", Name: "пусто"}); err == nil {
		t.Fatalf("ожидали ошибку пустого профиля")
	}
}

// Raw-сервер в профильном генераторе: провайдерский routing/dns вычищаются,
// его первичный аутбаунд переименовывается в тег rule-N, URI-серверы
// добавляются отдельными аутбаундами, работают правила юзера.
func TestBuildProfileConfigRawServer(t *testing.T) {
	raw := `{
	  "dns": {"servers": ["8.8.8.8"], "tag": "dns-in"},
	  "inbounds": [{"tag": "socks", "protocol": "socks", "listen": "1.2.3.4", "port": 1}],
	  "meta": {"serverDescription": "Нидерланды"},
	  "outbounds": [
	    {"protocol": "vless", "tag": "proxy", "settings": {"vnext": [{"address": "nl.example.com", "port": 443}]}},
	    {"protocol": "freedom", "tag": "direct-out"},
	    {"protocol": "blackhole", "tag": "block-out"}
	  ],
	  "routing": {"rules": [{"type": "field", "network": "tcp,udp", "outboundTag": "proxy"}]}
	}`
	pp := &config.ProxyProfile{
		ID: "pp9", Name: "Raw", SelectedServerID: "r1",
		Servers: []config.Profile{
			{ID: "r1", Name: "Провайдер", Type: config.ProfileTypeRaw, RawJSON: []byte(raw)},
			{ID: "u1", Name: "Своя", Type: config.ProfileTypeURI,
				URI: "vless://u@h:1?type=tcp&security=tls#own"},
		},
		Rules: []config.RoutingRule{
			{ID: "1", Name: "2ip", Enabled: true, Domains: []string{"2ip.io"}, Outbound: "sv:u1"},
		},
	}
	res, err := BuildProfileConfig(proxyTestStore(), pp)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	var doc map[string]any
	if json.Unmarshal(res.Config, &doc) != nil {
		t.Fatalf("json")
	}
	// Провайдерский routing не должен просочиться.
	rt, _ := doc["routing"].(map[string]any)
	rules, _ := rt["rules"].([]any)
	for _, item := range rules {
		r, _ := item.(map[string]any)
		dom, _ := r["domain"].([]any)
		if len(dom) == 0 {
			continue
		}
		if d, _ := dom[0].(string); d == "2ip.io" {
			if tg, _ := r["outboundTag"].(string); tg != "rule-2" {
				t.Fatalf("правило 2ip.io должно вести на rule-2, получили %q", tg)
			}
		}
	}
	if len(rules) != 1 {
		t.Fatalf("ровно одно правило юзера, есть %d", len(rules))
	}
	// Провайдерские dns/meta не должны просочиться.
	if _, ok := doc["dns"]; ok {
		t.Fatalf("провайдерский dns не должен присутствовать")
	}
	if _, ok := doc["meta"]; ok {
		t.Fatalf("провайдерский meta не должен присутствовать")
	}
	// Аутбаунды: первичный raw → rule-1 (дефолт, первым), URI → rule-2;
	// провайдерские freedom/blackhole/dns не тянутся (наши direct/block
	// единственные, иначе дубли тегов валят ядро).
	obs, _ := doc["outbounds"].([]any)
	tags := map[string]bool{}
	for _, item := range obs {
		m, _ := item.(map[string]any)
		tg, _ := m["tag"].(string)
		tags[tg] = true
	}
	for _, want := range []string{"rule-1", "rule-2", "direct", "block"} {
		if tags["direct-out"] || tags["block-out"] {
			t.Fatalf("служебные аутбаунды провайдера не должны тянуться: %v", tags)
		}
		if !tags[want] {
			t.Fatalf("нет аутбаунда %s: %v", want, tags)
		}
	}
	first, _ := obs[0].(map[string]any)
	if tg, _ := first["tag"].(string); tg != "rule-1" {
		t.Fatalf("дефолт — raw-сервер rule-1, получили %v", tg)
	}
}
