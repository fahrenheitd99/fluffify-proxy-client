package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProxyProfileRoundTrip(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)

	pp := ProxyProfile{
		ID:             "pp-test-1",
		Name:           "Тест-профиль",
		UserAgent:      "FluffifyUA/1.0",
		SendHWID:       true,
		CustomHWID:     "hw-123",
		RoutingEnabled: true,
		Rules: []RoutingRule{{
			ID:       "r1",
			Name:     "ru",
			Enabled:  true,
			Domains:  []string{"geosite:ru"},
			Outbound: "sv:srv-2",
		}},
		Servers: []Profile{
			{ID: "srv-1", Name: "Первый", Type: ProfileTypeURI, URI: "vless://a@h:1?x=1"},
			{ID: "srv-2", Name: "Второй", Type: ProfileTypeURI, URI: "vless://b@h:2?x=2"},
		},
		Subscriptions: []Subscription{{ID: "sub-1", Name: "Подписка", URL: "https://x/y"}},
	}
	if err := SaveProxyProfile(&pp); err != nil {
		t.Fatalf("save: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ProxyProfilesDir(), "pp-test-1.json")); err != nil {
		t.Fatalf("файл профиля не создан: %v", err)
	}

	pps, err := LoadProxyProfiles()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(pps) != 1 || pps[0].ID != "pp-test-1" || pps[0].UserAgent != "FluffifyUA/1.0" {
		t.Fatalf("неверное содержимое: %+v", pps)
	}
	if !pps[0].ServerActive("srv-2") || pps[0].ServerActive("srv-1") {
		t.Fatalf("ServerActive: активен srv-2, не активен srv-1")
	}
	if lbl := pps[0].OutboundLabel(pps[0].Rules[0]); lbl != "Второй" {
		t.Fatalf("OutboundLabel = %q, ждали %q", lbl, "Второй")
	}

	if err := DeleteProxyProfile("pp-test-1"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if pps, _ := LoadProxyProfiles(); len(pps) != 0 {
		t.Fatalf("профиль не удалён")
	}
}
