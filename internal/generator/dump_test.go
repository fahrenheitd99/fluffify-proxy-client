package generator

import (
	"encoding/json"
	"strings"
	"testing"

	"xray-tui/internal/config"
)

// Raw JSON профиль должен открываться целиком, в сыром виде: все outbound'ы,
// балансеры и observatory — ничего не вырезается и не переставляется.
func TestDumpProfileJSONRawKeepsWholeConfig(t *testing.T) {
	raw := []byte(`{
  "inbounds": [{"protocol": "dokodemo-door"}],
  "outbounds": [
    {"protocol": "freedom", "tag": "direct"},
    {"protocol": "vless", "tag": "node1", "settings": {"vnext": []},
     "streamSettings": {"network": "xhttp", "security": "reality"}}
  ],
  "balancers": [{"tag": "bal", "selector": ["node1"]}],
  "observatory": {"subjectSelector": ["node1"]},
  "routing": {"rules": [{"inboundTag": ["x"], "balancerTag": "bal"}]}
}`)
	prof := &config.Profile{ID: "p1", Name: "raw node", Type: config.ProfileTypeRaw, RawJSON: raw}

	out, err := DumpProfileJSON(prof)
	if err != nil {
		t.Fatalf("DumpProfileJSON: %v", err)
	}
	s := string(out)

	for _, want := range []string{`"balancers"`, `"observatory"`, `"node1"`, `"freedom"`, `"balancerTag"`} {
		if !strings.Contains(s, want) {
			t.Fatalf("в дампе нет %s:\n%s", want, s)
		}
	}
	// Отступ в 4 пробела.
	if !strings.Contains(s, "\n    \"outbounds\"") {
		t.Fatalf("нет отступа 4 пробела:\n%s", s)
	}
	// Содержимое эквивалентно исходнику.
	var orig, dumped map[string]any
	if err := json.Unmarshal(raw, &orig); err != nil {
		t.Fatalf("исходник невалиден: %v", err)
	}
	if err := json.Unmarshal(out, &dumped); err != nil {
		t.Fatalf("дамп невалиден: %v", err)
	}
	a, _ := json.Marshal(orig)
	b, _ := json.Marshal(dumped)
	if string(a) != string(b) {
		t.Fatalf("дамп изменил содержимое:\norig=%s\ndump=%s", a, b)
	}
}

// URI профиль: дамп — outbound сервера, собираемый так же, как в конфиге.
func TestDumpProfileJSONURIOutbound(t *testing.T) {
	prof := &config.Profile{
		ID:   "p2",
		Name: "vless",
		Type: config.ProfileTypeURI,
		URI:  "vless://u@h:443?type=xhttp&security=reality&pbk=k#N",
	}
	out, err := DumpProfileJSON(prof)
	if err != nil {
		t.Fatalf("DumpProfileJSON: %v", err)
	}
	var ob map[string]any
	if err := json.Unmarshal(out, &ob); err != nil {
		t.Fatalf("дамп невалиден: %v", err)
	}
	if ob["protocol"] != "vless" {
		t.Fatalf("protocol = %v, want vless", ob["protocol"])
	}
	if _, ok := ob["streamSettings"]; !ok {
		t.Fatalf("нет streamSettings:\n%s", out)
	}
	if _, ok := ob["settings"]; !ok {
		t.Fatalf("нет settings:\n%s", out)
	}
}
