package generator

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"xray-tui/internal/config"
)

// Мини-конфиг ноды из подписки: провайдерский routing с балансером и
// гео-правилами (как у «Автовыбор EU» из реальных подписок).
func subscriptionNodeDoc() map[string]any {
	return map[string]any{
		"burstObservatory": map[string]any{
			"pingConfig":      map[string]any{"destination": "http://www.gstatic.com/generate_204"},
			"subjectSelector": []any{"proxy"},
		},
		"outbounds": []any{
			map[string]any{"protocol": "vless", "tag": "proxy"},
			map[string]any{"protocol": "vless", "tag": "proxy-2"},
			map[string]any{"protocol": "freedom", "tag": "direct"},
			map[string]any{"protocol": "blackhole", "tag": "block"},
		},
		"routing": map[string]any{
			"domainStrategy": "IPIfNonMatch",
			"balancers": []any{
				map[string]any{
					"tag":      "Balancer",
					"selector": []any{"proxy"},
				},
			},
			"rules": []any{
				map[string]any{"outboundTag": "direct", "protocol": []any{"bittorrent"}, "type": "field"},
				map[string]any{
					"balancerTag": "Balancer",
					"domain":      []any{"geosite:telegram", "domain:xbox.com", "domain:habr.com"},
					"type":        "field",
				},
				map[string]any{
					"outboundTag": "direct",
					"domain":      []any{"geosite:private", "geosite:category-ru"},
					"type":        "field",
				},
				map[string]any{
					"outboundTag": "direct",
					"ip":          []any{"geoip:ru", "geoip:private"},
					"type":        "field",
				},
			},
		},
	}
}

func marshalDoc(t *testing.T, doc map[string]any) []byte {
	t.Helper()
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func unmarshalCfg(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func rulesOf(t *testing.T, doc map[string]any) []map[string]any {
	t.Helper()
	routing, _ := doc["routing"].(map[string]any)
	list, _ := routing["rules"].([]any)
	out := make([]map[string]any, 0, len(list))
	for _, item := range list {
		rule, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("правило не является объектом: %v", item)
		}
		out = append(out, rule)
	}
	return out
}

func TestStripUnresolvableGeoTokens(t *testing.T) {
	none := geoAssets{}
	full := geoAssets{site: true, ip: true}
	siteOnly := geoAssets{site: true}

	// Санитайзер мутирует правила, поэтому для каждого варианта нужен
	// свежий слайс.
	newRules := func() []any {
		return []any{
			map[string]any{"domain": []any{"geosite:private"}, "outboundTag": "direct"},
			map[string]any{"ip": []any{"geoip:ru", "geoip:private"}, "outboundTag": "direct"},
			map[string]any{"balancerTag": "Balancer", "domain": []any{"geosite:telegram", "domain:xbox.com"}},
			map[string]any{"port": "443", "ip": []any{"geoip:cn"}},
			map[string]any{"domain": []any{"domain:example.com", "regexp:.*\\.local$"}},
			map[string]any{"ip": []any{"0.0.0.0/0"}, "outboundTag": "proxy"},
		}
	}

	got := stripUnresolvableGeoTokens(newRules(), none)
	if len(got) != 4 {
		t.Fatalf("без геобаз должны остаться 4 правила, осталось %d: %v", len(got), got)
	}
	if doms, _ := got[0].(map[string]any)["domain"].([]any); len(doms) != 1 || doms[0] != "domain:xbox.com" {
		t.Fatalf("из balancer-правила должен вырезаться только geosite:, осталось %v", doms)
	}
	if tag := got[0].(map[string]any)["balancerTag"]; tag != "Balancer" {
		t.Fatalf("balancerTag должен сохраниться, осталось %v", got[0])
	}
	if port := got[1].(map[string]any)["port"]; port != "443" {
		t.Fatalf("правило с портом должно остаться, осталось %v", got[1])
	}
	if _, hasIP := got[1].(map[string]any)["ip"]; hasIP {
		t.Fatal("geoip:cn без файла должен быть вырезан")
	}

	got = stripUnresolvableGeoTokens(newRules(), full)
	if len(got) != 6 {
		t.Fatalf("с готовыми геобазами не должно вырезаться ничего, осталось %d", len(got))
	}

	got = stripUnresolvableGeoTokens(newRules(), siteOnly)
	if len(got) != 5 {
		t.Fatalf("только geosite.dat: geoip-условия вырезаются, осталось %d: %v", len(got), got)
	}
	if doms, _ := got[0].(map[string]any)["domain"].([]any); doms[0] != "geosite:private" {
		t.Fatalf("geosite:private при готовом geosite.dat сохраняется, осталось %v", doms)
	}
	if doms, _ := got[1].(map[string]any)["domain"].([]any); len(doms) != 2 {
		t.Fatalf("geosite:telegram при готовом geosite.dat сохраняется, осталось %v", doms)
	}
	if port := got[2].(map[string]any)["port"]; port != "443" {
		t.Fatalf("правило с портом должно остаться, осталось %v", got[2])
	}
	if ips, _ := got[4].(map[string]any)["ip"].([]any); len(ips) != 1 || ips[0] != "0.0.0.0/0" {
		t.Fatalf("CIDR должен сохраниться, осталось %v", got[4])
	}
}

func TestRuleHasMatcher(t *testing.T) {
	if ruleHasMatcher(map[string]any{}) {
		t.Fatal("пустое правило не имеет условий")
	}
	if !ruleHasMatcher(map[string]any{"port": "443"}) {
		t.Fatal("порт — условие")
	}
	if !ruleHasMatcher(map[string]any{"protocol": []any{"bittorrent"}}) {
		t.Fatal("protocol — условие")
	}
}

func TestPruneUnusedBalancers(t *testing.T) {
	doc := subscriptionNodeDoc()

	// Балансер используется правилом — сохраняется вместе с observatory.
	pruneUnusedBalancers(doc)
	if _, ok := doc["burstObservatory"]; !ok {
		t.Fatal("используемый балансер требует observatory")
	}
	routing, _ := doc["routing"].(map[string]any)
	if _, ok := routing["balancers"].([]any); !ok {
		t.Fatal("используемый балансер не должен удаляться")
	}

	// Ссылок на балансер нет — balancers и observatory удаляются.
	delete(routing["rules"].([]any)[1].(map[string]any), "balancerTag")
	pruneUnusedBalancers(doc)
	if _, ok := doc["burstObservatory"]; ok {
		t.Fatal("burstObservatory без балансеров — мусор")
	}
	if _, ok := routing["balancers"]; ok {
		t.Fatal("balancers без ссылок из правил — мусор")
	}

	// routing отсутствует, observatory остался — мусор.
	doc = map[string]any{"observatory": map[string]any{}}
	pruneUnusedBalancers(doc)
	if _, ok := doc["observatory"]; ok {
		t.Fatal("observatory без routing — мусор")
	}
}

func TestPrepareRawJSONSanitizeReplace(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir()) // геобазы не скачаны

	opts := Options{
		Listen:         "127.0.0.1",
		SocksPort:      10808,
		RoutingEnabled: true,
		RoutingProfile: &config.RoutingProfile{RawJSONMode: "replace"},
	}
	doc := unmarshalCfg(t, marshalDoc(t, subscriptionNodeDoc()))
	patched, _, _, err := PrepareRawJSON(marshalDoc(t, doc), opts)
	if err != nil {
		t.Fatal(err)
	}
	got := unmarshalCfg(t, patched)

	if _, ok := got["burstObservatory"]; ok {
		t.Fatal("replace: burstObservatory должен удаляться")
	}
	routing, _ := got["routing"].(map[string]any)
	if _, ok := routing["balancers"]; ok {
		t.Fatal("replace: balancers провайдера должны удаляться")
	}
	rules := rulesOf(t, got)
	for _, rule := range rules {
		if tag, _ := rule["balancerTag"].(string); tag != "" {
			t.Fatalf("replace: ссылок на балансер провайдера быть не должно: %v", rule)
		}
	}
}

func TestPrepareRawJSONSanitizePrepend(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir()) // геобазы не скачаны

	opts := Options{
		Listen:         "127.0.0.1",
		SocksPort:      10808,
		RoutingEnabled: true,
		RoutingProfile: &config.RoutingProfile{
			RawJSONMode: "prepend",
			Rules: []config.RoutingRule{
				{IPs: []string{"0.0.0.0/0"}, Outbound: "proxy", Enabled: true},
			},
		},
	}
	doc := unmarshalCfg(t, marshalDoc(t, subscriptionNodeDoc()))
	patched, _, _, err := PrepareRawJSON(marshalDoc(t, doc), opts)
	if err != nil {
		t.Fatal(err)
	}
	got := unmarshalCfg(t, patched)

	// Балансер провайдера продолжает работать как задумано.
	if _, ok := got["burstObservatory"]; !ok {
		t.Fatal("prepend: burstObservatory должен сохраняться")
	}
	routing, _ := got["routing"].(map[string]any)
	if _, ok := routing["balancers"].([]any); !ok {
		t.Fatal("prepend: balancers должны сохраняться")
	}

	rules := rulesOf(t, got)
	if len(rules) != 3 {
		t.Fatalf("prepend: ждали 3 правила (наше + 2 нодных), осталось %d: %v", len(rules), rules)
	}
	if _, isOurs := rules[0]["ip"].([]any); !isOurs {
		t.Fatalf("prepend: наши правила должны идти первыми, получено %v", rules[0])
	}
	if _, isTorrent := rules[1]["protocol"].([]any); !isTorrent {
		t.Fatalf("prepend: правило bittorrent должно остаться, получено %v", rules[1])
	}
	if bal, _ := rules[2]["balancerTag"].(string); bal != "Balancer" {
		t.Fatalf("prepend: balancer-правило должно сохраниться, получено %v", rules[2])
	}
	if doms, _ := rules[2]["domain"].([]any); len(doms) != 2 {
		t.Fatalf("prepend: из balancer-правила должен вырезаться только geosite:, осталось %v", doms)
	}
}

func TestPrepareRawJSONSanitizeGeoReady(t *testing.T) {
	data := t.TempDir()
	dir := filepath.Join(data, "xray-tui", "geo", config.DefaultGeoProviderID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"geosite.dat", "geoip.dat"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("stub"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("XDG_DATA_HOME", data)

	opts := Options{
		Listen:         "127.0.0.1",
		SocksPort:      10808,
		RoutingEnabled: true,
		RoutingProfile: &config.RoutingProfile{RawJSONMode: "prepend"},
	}
	patched, _, _, err := PrepareRawJSON(marshalDoc(t, subscriptionNodeDoc()), opts)
	if err != nil {
		t.Fatal(err)
	}
	got := unmarshalCfg(t, patched)
	rules := rulesOf(t, got)
	if len(rules) != 4 {
		t.Fatalf("с готовыми геобазами нодные правила сохраняются целиком, осталось %d", len(rules))
	}
	if doms, _ := rules[1]["domain"].([]any); doms[0] != "geosite:telegram" {
		t.Fatalf("geosite:telegram должен сохраниться, осталось %v", doms)
	}
}

func TestPrepareRawJSONRoutingOffUntouched(t *testing.T) {
	raw := marshalDoc(t, subscriptionNodeDoc())

	for name, opts := range map[string]Options{
		"routing off": {Listen: "127.0.0.1", SocksPort: 10808},
		"mode off": {Listen: "127.0.0.1", SocksPort: 10808, RoutingEnabled: true,
			RoutingProfile: &config.RoutingProfile{RawJSONMode: "off"}},
	} {
		patched, _, _, err := PrepareRawJSON(raw, opts)
		if err != nil {
			t.Fatal(err)
		}
		got := unmarshalCfg(t, patched)
		if _, ok := got["burstObservatory"]; !ok {
			t.Fatalf("%s: нода не должна трогаться", name)
		}
		routing, _ := got["routing"].(map[string]any)
		list, _ := routing["rules"].([]any)
		if len(list) != 4 {
			t.Fatalf("%s: нодные правила должны сохраниться целиком, осталось %d", name, len(list))
		}
	}
}
