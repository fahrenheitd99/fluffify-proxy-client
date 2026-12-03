package generator

import (
	"strings"

	"xray-tui/internal/config"
	"xray-tui/internal/geo"
)

// Санитайзер Raw JSON конфигов нод из подписок.
//
// Провайдеры подписок часто кладут в JSON-ноду полный конфиг Xray: routing
// с правилами на geosite:/geoip:, balancers, observatory. Приложение не
// качает геофайлы само (только по явному выбору пользователя через
// провайдера геобаз), поэтому такой конфиг:
//   - падает на старте ядра с «failed to load GeoIP/GeoSite», когда файлов
//     геобаз нет;
//   - тащит фоновые observatory-пинги, когда балансер никем не используется.
//
// Санитайзер вырезает гео-условия, для которых нет файлов, и неиспользуемые
// балансеры. Условия с готовыми файлами сохраняются, поэтому балансеры
// работают так, как задумано провайдером.

// geoAssets отражает готовность файлов геобаз, с которыми будет работать ядро.
type geoAssets struct {
	site bool // geosite.dat
	ip   bool // geoip.dat
}

// geoAssetsFor сообщает, какие геофайлы доступны для провайдера геобаз профиля.
func geoAssetsFor(providerID string) geoAssets {
	st := geo.Check(config.GeoProviderDir(providerID))
	return geoAssets{site: st.HasSite, ip: st.HasIP}
}

// geoTokenKind классифицирует гео-токен вида «geosite:cat» / «geoip:cat»
// (регистр префикса не важен). Возвращает "site", "ip" или "".
func geoTokenKind(value string) string {
	prefix, _, found := strings.Cut(value, ":")
	if !found {
		return ""
	}
	switch strings.ToLower(prefix) {
	case "geosite":
		return "site"
	case "geoip":
		return "ip"
	}
	return ""
}

// stripUnresolvableGeoTokens вырезает из правил routing условия geosite:/geoip:,
// для которых нет файлов геобаз: без файлов ядро падает на старте. Правило,
// оставшееся без условий, удаляется целиком — оно не осмысленно.
func stripUnresolvableGeoTokens(rules []any, assets geoAssets) []any {
	out := make([]any, 0, len(rules))
	for _, item := range rules {
		rule, ok := item.(map[string]any)
		if !ok {
			out = append(out, item)
			continue
		}
		for _, field := range []string{"domain", "ip"} {
			list, _ := rule[field].([]any)
			if len(list) == 0 {
				continue
			}
			kept := make([]any, 0, len(list))
			for _, v := range list {
				s, _ := v.(string)
				switch geoTokenKind(s) {
				case "site":
					if assets.site {
						kept = append(kept, v)
					}
				case "ip":
					if assets.ip {
						kept = append(kept, v)
					}
				default:
					kept = append(kept, v)
				}
			}
			if len(kept) == 0 {
				delete(rule, field)
			} else {
				rule[field] = kept
			}
		}
		if !ruleHasMatcher(rule) {
			continue
		}
		out = append(out, rule)
	}
	return out
}

// ruleHasMatcher сообщает, есть ли в правиле хоть одно условие маршрутизации:
// Xray отвергает правила без условий как ошибку конфигурации.
func ruleHasMatcher(rule map[string]any) bool {
	for _, field := range []string{"domain", "domains", "ip", "network", "port", "source", "protocol", "inboundTag", "attrs", "user"} {
		switch v := rule[field].(type) {
		case []any:
			if len(v) > 0 {
				return true
			}
		case string:
			if v != "" {
				return true
			}
		case map[string]any:
			if len(v) > 0 {
				return true
			}
		}
	}
	return false
}

// pruneUnusedBalancers удаляет балансировочный мусор провайдера: balancers,
// на которые не ссылается ни одно правило, и observatory-блоки
// (burstObservatory/observatory), когда балансеры не используются — они лишь
// пингуют внешние ресурсы в фоне. Используемые балансеры сохраняются вместе
// с observatory: стратегиям leastLoad/leastPing нужен наблюдатель, без него
// ядро не стартует.
func pruneUnusedBalancers(doc map[string]any) {
	routing, ok := doc["routing"].(map[string]any)
	if !ok {
		delete(doc, "burstObservatory")
		delete(doc, "observatory")
		return
	}
	rules, _ := routing["rules"].([]any)
	used := map[string]bool{}
	for _, item := range rules {
		rule, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if tag, _ := rule["balancerTag"].(string); tag != "" {
			used[tag] = true
		}
	}
	if len(used) == 0 {
		delete(routing, "balancers")
		delete(doc, "burstObservatory")
		delete(doc, "observatory")
		return
	}
	balancers, ok := routing["balancers"].([]any)
	if !ok {
		return
	}
	kept := make([]any, 0, len(balancers))
	for _, item := range balancers {
		b, ok := item.(map[string]any)
		if ok {
			if tag, _ := b["tag"].(string); tag != "" && !used[tag] {
				continue
			}
		}
		kept = append(kept, item)
	}
	if len(kept) == 0 {
		delete(routing, "balancers")
	} else {
		routing["balancers"] = kept
	}
}
