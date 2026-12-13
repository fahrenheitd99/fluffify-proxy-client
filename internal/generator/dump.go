package generator

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"xray-tui/internal/config"
	"xray-tui/internal/parser"
)

// proxyProtocols — протоколы, считающиеся «серверным» outbound'ом при поиске
// в сырых JSON-конфигах (в отличие от freedom/blackhole/dns/api служебных).
var proxyProtocols = map[string]bool{
	"vless":       true,
	"vmess":       true,
	"trojan":      true,
	"shadowsocks": true,
	"hysteria2":   true,
	"hysteria":    true,
	"wireguard":   true,
	"socks":       true,
	"http":        true,
}

// DumpProfileJSON возвращает JSON выбранного профиля для просмотра во
// внешнем редакторе (отступ 4 пробела). Содержимое не модифицируется —
// никакой санитизации, вырезаний и подстановок.
//
//   - Raw JSON профили (в них живут балансеры): весь исходный конфиг как
//     есть — все outbound'ы, observatory, routing, всё что провайдер положил.
//   - URI профили: outbound сервера, собираемый тем же BuildOutbound, что
//     попадает в реальный конфиг запуска (единственный «raw» источник
//     для URI — ссылка, конфига в профиле нет).
func DumpProfileJSON(prof *config.Profile) ([]byte, error) {
	if prof == nil {
		return nil, errors.New("профиль не выбран")
	}
	if prof.Type == config.ProfileTypeRaw {
		var doc map[string]any
		if err := json.Unmarshal(prof.RawJSON, &doc); err != nil {
			return nil, fmt.Errorf("некорректный JSON профиля: %w", err)
		}
		return json.MarshalIndent(doc, "", "    ")
	}
	node, err := parser.ParseURI(prof.URI)
	if err != nil {
		return nil, fmt.Errorf("ошибка парсинга %q: %w", prof.Name, err)
	}
	ob, err := BuildOutbound(node, "proxy")
	if err != nil {
		return nil, err
	}
	return json.MarshalIndent(ob, "", "    ")
}

// firstProxyOutbound — первый outbound с прокси-протоколом; если таких нет,
// первый имеющийся outbound (или nil, когда список пуст).
func firstProxyOutbound(doc map[string]any) map[string]any {
	outs, _ := doc["outbounds"].([]any)
	var first map[string]any
	for _, item := range outs {
		ob, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if first == nil {
			first = ob
		}
		proto, _ := ob["protocol"].(string)
		if proxyProtocols[strings.ToLower(strings.TrimSpace(proto))] {
			return ob
		}
	}
	return first
}
