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
		SelectedServerID: "s1",

		Rules: []config.RoutingRule{
			{ID: "r1", Name: "ru", Enabled: true, Domains: []string{"geosite:ru"}, Outbound: "sv:s2"},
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
	res, err := BuildForProxyProfile(proxyTestStore(), pp)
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
	// Сервер s2 — второй в списке: его тег rule-2 (основной s1 — proxy).
	if !tags["proxy"] || !tags["direct"] || !tags["block"] || !tags["rule-2"] {
		t.Fatalf("нет ожидаемых аутбаундов: %v", tags)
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

	// Глобальные серверы не должны просочиться: outbound основного сервера —
	// единственный proxy-tagged.
	for _, ob := range obs {
		m, _ := ob.(map[string]any)
		if tg, _ := m["tag"].(string); tg == "sv:s1" {
			t.Fatalf("основной сервер дублируется как alias")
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
	res, err := BuildForProxyProfile(proxyTestStore(), pp)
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
	if _, err := BuildForProxyProfile(proxyTestStore(), &config.ProxyProfile{ID: "pp3", Name: "пусто"}); err == nil {
		t.Fatalf("ожидали ошибку пустого профиля")
	}
}
