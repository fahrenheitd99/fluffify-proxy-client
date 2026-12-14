package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ProxyProfile — изолированный профиль прокси: собственные серверы,
// подписки и правила роутинга. Хранится отдельным JSON-файлом в каталоге
// proxprofiles/ рядом со store.json — профили не пересекаются ни при
// каких обстоятельствах. Глобальные настройки (режим, порты, DNS, TUN,
// sniffing, авторизация, логи, сортировки, URL пинга, автозапуск,
// автоподключение, темы) принадлежат глобальному Store и в профиль не
// попадают.
type ProxyProfile struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// UserAgent и HWID — собственные идентификаторы профиля: используются
	// в подписках этого профиля и НЕ берутся из глобальных настроек.
	UserAgent  string `json:"user_agent,omitempty"`
	SendHWID   bool   `json:"send_hwid"`
	CustomHWID string `json:"custom_hwid,omitempty"`

	// SelectedServerID — основной аутбаунд профиля (как выбранный сервер
	// в глобальном списке): трафик без совпадений с правилами идёт в него.
	SelectedServerID string `json:"selected_server_id,omitempty"`

	// Правила профиля (вкладка «Правила»): собственный набор — структура
	// как у глобального роутинга, но полностью изолированная.
	RoutingEnabled bool          `json:"routing_enabled"`
	DomainStrategy string        `json:"domain_strategy,omitempty"`
	Rules          []RoutingRule `json:"rules"`

	Servers       []Profile      `json:"servers"`
	Subscriptions []Subscription `json:"subscriptions"`

	path string
}

// ProxyProfilesDir — каталог изолированных профилей рядом со store.json.
func ProxyProfilesDir() string {
	return filepath.Join(filepath.Dir(StorePath()), "proxprofiles")
}

// LoadProxyProfiles читает все профили из каталога (по алфавиту имён).
func LoadProxyProfiles() ([]ProxyProfile, error) {
	dir := ProxyProfilesDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []ProxyProfile
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		var pp ProxyProfile
		if json.Unmarshal(data, &pp) != nil || pp.ID == "" {
			continue
		}
		pp.path = filepath.Join(dir, e.Name())
		out = append(out, pp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// SaveProxyProfile пишет профиль в собственный файл.
func SaveProxyProfile(pp *ProxyProfile) error {
	if pp.ID == "" {
		pp.ID = NewID()
	}
	dir := ProxyProfilesDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	pp.path = filepath.Join(dir, pp.ID+".json")
	data, err := json.MarshalIndent(pp, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(pp.path, data, 0o600)
}

// DeleteProxyProfile удаляет файл профиля.
func DeleteProxyProfile(id string) error {
	if id == "" {
		return nil
	}
	err := os.Remove(filepath.Join(ProxyProfilesDir(), id+".json"))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// FindServer ищет сервер профиля по ID.
func (pp *ProxyProfile) FindServer(id string) *Profile {
	for i := range pp.Servers {
		if pp.Servers[i].ID == id {
			return &pp.Servers[i]
		}
	}
	return nil
}

// ServerActive сообщает, используется ли сервер как аутбаунд: основной
// (SelectedServerID) или вписан в какое-то правило ("sv:<id>").
func (pp *ProxyProfile) ServerActive(id string) bool {
	if pp.SelectedServerID == id {
		return true
	}
	for _, r := range pp.Rules {
		if r.Outbound == "sv:"+id {
			return true
		}
	}
	return false
}

// OutboundLabel — человеческое имя аутбаунда правила: direct/block или
// имя сервера профиля.
func (pp *ProxyProfile) OutboundLabel(rule RoutingRule) string {
	switch rule.Outbound {
	case "direct":
		return "direct"
	case "block":
		return "block"
	}
	if srv := pp.FindServer(strings.TrimPrefix(rule.Outbound, "sv:")); srv != nil {
		return srv.Name
	}
	return "proxy"
}

// TouchSub обновляет отметку времени у подписки профиля.
func (pp *ProxyProfile) TouchSub(subID string) {
	for i := range pp.Subscriptions {
		if pp.Subscriptions[i].ID == subID {
			pp.Subscriptions[i].UpdatedAt = time.Now()
		}
	}
}
