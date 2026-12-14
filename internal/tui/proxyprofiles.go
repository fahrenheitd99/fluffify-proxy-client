package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"xray-tui/internal/apperr"
	"xray-tui/internal/config"
	"xray-tui/internal/generator"
	"xray-tui/internal/ipc"
	"xray-tui/internal/osutil"
	"xray-tui/internal/parser"
	"xray-tui/internal/uiutil"
)

// --- Состояние ---

// ppFormState — форма создания изолированного профиля: имя, User-Agent
// и HWID принадлежат профилю и не берутся из глобальных настроек.
type ppFormState struct {
	active     bool
	step       int // 0=имя, 1=UA, 2=HWID вкл/выкл, 3=свой HWID
	name       string
	ua         string
	sendHWID   bool
	customHWID string
	editID     string // "" — создание

	namePasted bool
	uaPasted   bool
	hwidPasted bool
}

type ppSubFormState struct {
	active bool
	step   int // 0=URL, 1=имя
	url    string
	name   string

	urlPasted bool
}

type ppNodeFormState struct {
	active bool
	uri    string

	pasted bool
}

type ppRuleFormState struct {
	active bool
	step   int // 0=тип, 1=значение
	kind   int // 0=домены, 1=IP, 2=порт
	value  string

	valuePasted bool
}

// ppOutPicker — модальное окно выбора аутбаунда правила: direct/block
// сверху, ниже — серверы этого профиля (включая группы подписок).
type ppOutPicker struct {
	active  bool
	ruleIdx int // индекс правила в ppOpen.Rules
	cursor  int
}

type ppRow struct {
	isHeader  bool
	title     string
	serverIdx int    // индекс в ppOpen.Servers (-1 — не сервер)
	ruleIdx   int    // индекс в ppOpen.Rules (-1)
	groupID   string // для заголовков групп / direct|block в модалке
	info      *config.SubInfo
	pickIdx   int // позиция строки в модалке аутбаунда (-1 — не выбор)
}

// proxySubsDone — результат обновления подписок изолированного профиля.
type proxySubsDone struct {
	err error
	pp  config.ProxyProfile
}

// --- Хелперы ---

func (m model) ppActive() bool {
	return m.status != nil && m.status.Running &&
		strings.HasPrefix(m.status.ProfileID, "pp:")
}

func (m model) ppActiveID() string {
	if m.ppActive() {
		return strings.TrimPrefix(m.status.ProfileID, "pp:")
	}
	return ""
}

func (m model) ppRunning(id string) bool { return m.ppActiveID() == id }

func (m model) ppCircle(id string) string {
	if m.ppRunning(id) {
		return styleAccent.Render("● ")
	}
	return styleMuted.Render("○ ")
}

// refreshPPs перечитает список изолированных профилей с диска.
func (m *model) refreshPPs() {
	m.pps, _ = config.LoadProxyProfiles()
}

// ppSave сохраняет открытый профиль и обновляет кэш списка.
func (m *model) ppSave() {
	if m.ppOpen == nil {
		return
	}
	_ = config.SaveProxyProfile(m.ppOpen)
	m.refreshPPs()
}

func (m model) ppOpenIdx() int {
	if m.ppOpen == nil {
		return -1
	}
	for i := range m.pps {
		if m.pps[i].ID == m.ppOpen.ID {
			return i
		}
	}
	return -1
}

// ppInForm — открыт ли какой-то модальный ввод профильного экрана.
func (m model) ppInForm() bool {
	if m.ppForm.active {
		return true
	}
	if m.ppOpen == nil {
		return false
	}
	return m.ppOutPicker.active || m.ppRuleForm.active ||
		m.ppSubForm.active || m.ppNodeForm.active
}

// --- Клавиатура: вкладка «Профили прокси» ---

func (m model) handleProfilesKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if m.ppForm.active {
		return m.handlePPFormKey(msg)
	}
	if m.ppOpen != nil {
		if m.ppOutPicker.active {
			return m.handleOutPickerKey(key)
		}
		if m.ppRuleForm.active {
			return m.handlePPRuleFormKey(msg)
		}
		if m.ppSubForm.active {
			return m.handlePPSubFormKey(msg)
		}
		if m.ppNodeForm.active {
			return m.handlePPNodeFormKey(msg)
		}
		return m.handlePPOpenKey(key)
	}
	return m.handlePPListKey(key)
}

func (m model) handlePPListKey(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "up", "k":
		if m.ppCursor > 0 {
			m.ppCursor--
		} else if len(m.pps) > 0 {
			m.ppCursor = len(m.pps) - 1
		}
	case "down", "j":
		if m.ppCursor < len(m.pps)-1 {
			m.ppCursor++
		} else {
			m.ppCursor = 0
		}
	case "a":
		m.ppForm = ppFormState{active: true, sendHWID: true}
	case "e":
		if m.ppCursor >= 0 && m.ppCursor < len(m.pps) {
			pp := m.pps[m.ppCursor]
			m.ppOpen = &pp
			m.ppTab = 0
			m.ppCursor = 0
			m.ppOffset = 0
		}
	case "d":
		if m.ppCursor >= 0 && m.ppCursor < len(m.pps) {
			pp := m.pps[m.ppCursor]
			if m.ppRunning(pp.ID) {
				return m.beginDisconnect()
			}
			if err := config.DeleteProxyProfile(pp.ID); err != nil {
				m.noticeErr = apperr.New("ui", "pp_delete_failed", err)
				return m, nil
			}
			m.refreshPPs()
			if m.ppCursor >= len(m.pps) {
				m.ppCursor = maxInt(0, len(m.pps)-1)
			}
			m.notice = "Профиль удалён"
			m.noticeErr = nil
		}
	case "enter", " ":
		if m.ppCursor >= 0 && m.ppCursor < len(m.pps) {
			pp := m.pps[m.ppCursor]
			if m.ppRunning(pp.ID) {
				return m.beginDisconnect()
			}
			return m.beginConnectProxy(pp, "Подключение профиля…")
		}
	}
	return m, nil
}

func (m model) handlePPOpenKey(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "esc", "backspace":
		m.ppSave()
		m.ppOpen = nil
		return m, nil
	case "tab":
		m.ppTab = 1 - m.ppTab
		m.ppCursor = 0
		m.ppOffset = 0
		return m, nil
	case "up", "k":
		if m.ppCursor > 0 {
			m.ppCursor--
		} else if n := len(m.ppRows()); n > 0 {
			m.ppCursor = n - 1
		}
	case "down", "j":
		if m.ppCursor < len(m.ppRows())-1 {
			m.ppCursor++
		} else {
			m.ppCursor = 0
		}
	case "a":
		if m.ppTab == 0 {
			m.ppSubForm = ppSubFormState{active: true}
		} else {
			m.ppRuleForm = ppRuleFormState{active: true}
		}
	case "n":
		if m.ppTab == 0 {
			m.ppNodeForm = ppNodeFormState{active: true}
		}
	case "r", "u", "U":
		if m.ppTab == 0 {
			return m, m.syncProxySubsCmd()
		}
	case " ":
		if m.ppTab == 1 && m.ppCursor < len(m.ppRows()) {
			row := m.ppRows()[m.ppCursor]
			if row.ruleIdx == -1 && !row.isHeader {
				m.ppOpen.RoutingEnabled = !m.ppOpen.RoutingEnabled
				m.ppSave()
			} else if row.ruleIdx >= 0 {
				m.ppOpen.Rules[row.ruleIdx].Enabled = !m.ppOpen.Rules[row.ruleIdx].Enabled
				m.ppSave()
			}
		}
	case "d":
		if m.ppTab == 0 && m.ppCursor < len(m.ppRows()) {
			row := m.ppRows()[m.ppCursor]
			if row.serverIdx >= 0 {
				return m.ppDeleteServer(row.serverIdx)
			}
		} else if m.ppTab == 1 && m.ppCursor < len(m.ppRows()) {
			row := m.ppRows()[m.ppCursor]
			if row.ruleIdx >= 0 {
				m.ppOpen.Rules = append(m.ppOpen.Rules[:row.ruleIdx],
					m.ppOpen.Rules[row.ruleIdx+1:]...)
				m.ppSave()
				if m.ppCursor >= len(m.ppRows()) {
					m.ppCursor = maxInt(0, len(m.ppRows())-1)
				}
			}
		}
	case "enter":
		if m.ppCursor >= len(m.ppRows()) {
			return m, nil
		}
		row := m.ppRows()[m.ppCursor]
		if m.ppTab == 0 {
			if row.serverIdx >= 0 {
				// Выбор основного аутбаунда профиля; при активном профиле —
				// переподключение с новым основным сервером.
				m.ppOpen.SelectedServerID = m.ppOpen.Servers[row.serverIdx].ID
				m.ppSave()
				if m.ppRunning(m.ppOpen.ID) {
					return m.beginConnectProxy(*m.ppOpen, "Переподключение профиля…")
				}
				m.notice = "Основной сервер профиля выбран"
				m.noticeErr = nil
			}
			return m, nil
		}
		// Вкладка правил: строка 0 — тумблер правил, остальные — правила.
		if row.ruleIdx == -1 && !row.isHeader {
			m.ppOpen.RoutingEnabled = !m.ppOpen.RoutingEnabled
			m.ppSave()
			return m, nil
		}
		if row.ruleIdx >= 0 {
			m.ppOutPicker = ppOutPicker{active: true, ruleIdx: row.ruleIdx}
			return m, nil
		}
	}
	return m, nil
}

func (m model) ppDeleteServer(idx int) (tea.Model, tea.Cmd) {
	srvID := m.ppOpen.Servers[idx].ID
	m.ppOpen.Servers = append(m.ppOpen.Servers[:idx], m.ppOpen.Servers[idx+1:]...)
	if m.ppOpen.SelectedServerID == srvID {
		m.ppOpen.SelectedServerID = ""
	}
	// Правила, ссылающиеся на удалённый сервер, возвращаются на proxy.
	for i := range m.ppOpen.Rules {
		if m.ppOpen.Rules[i].Outbound == "sv:"+srvID {
			m.ppOpen.Rules[i].Outbound = "proxy"
		}
	}
	m.ppSave()
	if m.ppCursor >= len(m.ppRows()) {
		m.ppCursor = maxInt(0, len(m.ppRows())-1)
	}
	return m, nil
}

// --- Форма профиля (имя / UA / HWID) — все поля сразу ---

func (m model) handlePPFormKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	f := m.ppForm
	key := msg.String()

	switch key {
	case "esc":
		m.ppForm = ppFormState{}
		return m, nil
	case "up":
		if f.step > 0 {
			f.step--
		}
		m.ppForm = f
		return m, nil
	case "down":
		if f.step < 3 {
			f.step++
		}
		m.ppForm = f
		return m, nil
	case "enter":
		if f.step == 0 && strings.TrimSpace(f.name) == "" {
			m.noticeErr = apperr.New("ui", "form_url", nil)
			return m, nil
		}
		if f.step < 3 {
			f.step++
			m.ppForm = f
			return m, nil
		}
		m.ppSaveForm(f)
		m.ppForm = ppFormState{}
		m.notice = "Профиль сохранён"
		m.noticeErr = nil
		return m, nil
	case "left", "right":
		if f.step == 2 {
			f.sendHWID = !f.sendHWID
		}
		m.ppForm = f
		return m, nil
	case " ":
		if f.step == 2 {
			f.sendHWID = !f.sendHWID
			m.ppForm = f
			return m, nil
		}
	case "backspace":
		switch f.step {
		case 0:
			f.name = trimLastRune(f.name)
		case 1:
			f.ua = trimLastRune(f.ua)
		case 3:
			f.customHWID = trimLastRune(f.customHWID)
		}
		m.ppForm = f
		return m, nil
	}

	// Печатный ввод и вставка (в т.ч. скопированный текст пачкой рун).
	if add := extractInputText(msg); add != "" {
		switch f.step {
		case 0:
			f.name += add
		case 1:
			f.ua += add
		case 3:
			f.customHWID += add
		}
	}
	m.ppForm = f
	return m, nil
}

func (m *model) ppSaveForm(f ppFormState) {
	if f.editID == "" {
		pp := config.ProxyProfile{
			ID:         config.NewID(),
			Name:       strings.TrimSpace(f.name),
			UserAgent:  strings.TrimSpace(f.ua),
			SendHWID:   f.sendHWID,
			CustomHWID: strings.TrimSpace(f.customHWID),
		}
		_ = config.SaveProxyProfile(&pp)
	} else {
		for i := range m.pps {
			if m.pps[i].ID == f.editID {
				m.pps[i].Name = strings.TrimSpace(f.name)
				m.pps[i].UserAgent = strings.TrimSpace(f.ua)
				m.pps[i].SendHWID = f.sendHWID
				m.pps[i].CustomHWID = strings.TrimSpace(f.customHWID)
				_ = config.SaveProxyProfile(&m.pps[i])
				if m.ppOpen != nil && m.ppOpen.ID == f.editID {
					pp := m.pps[i]
					m.ppOpen = &pp
				}
				break
			}
		}
	}
	m.refreshPPs()
}

// --- Форма подписки профиля ---

func (m model) handlePPSubFormKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	f := m.ppSubForm
	key := msg.String()

	switch key {
	case "esc":
		m.ppSubForm = ppSubFormState{}
		return m, nil
	case "up":
		if f.step > 0 {
			f.step--
		}
		m.ppSubForm = f
		return m, nil
	case "down":
		if f.step < 1 {
			f.step++
		}
		m.ppSubForm = f
		return m, nil
	case "enter":
		if f.step == 0 {
			if strings.TrimSpace(f.url) == "" {
				m.noticeErr = apperr.New("ui", "form_url", nil)
				return m, nil
			}
			f.step = 1
			m.ppSubForm = f
			return m, nil
		}
		sub := config.Subscription{
			ID:         config.NewID(),
			Name:       strings.TrimSpace(f.name),
			URL:        strings.TrimSpace(f.url),
			UserAgent:  m.ppOpen.UserAgent,
			SendHWID:   m.ppOpen.SendHWID,
			CustomHWID: m.ppOpen.CustomHWID,
		}
		m.ppOpen.Subscriptions = append(m.ppOpen.Subscriptions, sub)
		m.ppSave()
		m.ppSubForm = ppSubFormState{}
		m.notice = "Подписка добавлена, обновление…"
		m.noticeErr = nil
		return m, m.syncProxySubsCmd()
	case "backspace":
		if f.step == 0 {
			f.url = trimLastRune(f.url)
		} else {
			f.name = trimLastRune(f.name)
		}
		m.ppSubForm = f
		return m, nil
	}

	if add := extractInputText(msg); add != "" {
		if f.step == 0 {
			f.url += add
		} else {
			f.name += add
		}
	}
	m.ppSubForm = f
	return m, nil
}

// --- Форма ручного узла профиля ---

func (m model) handlePPNodeFormKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	f := m.ppNodeForm
	key := msg.String()

	switch key {
	case "esc":
		m.ppNodeForm = ppNodeFormState{}
		return m, nil
	case "enter":
		uri := strings.TrimSpace(f.uri)
		if uri == "" {
			m.noticeErr = apperr.New("ui", "form_url", nil)
			return m, nil
		}
		node, err := parser.ParseURI(uri)
		if err != nil {
			m.noticeErr = apperr.New("ui", "parse_failed", err)
			return m, nil
		}
		m.ppOpen.Servers = append(m.ppOpen.Servers, config.Profile{
			ID:       config.NewID(),
			Name:     node.Name,
			Type:     config.ProfileTypeURI,
			Protocol: node.Protocol,
			Address:  node.Address,
			Port:     node.Port,
			URI:      uri,
			AddedAt:  time.Now(),
		})
		m.ppSave()
		m.ppNodeForm = ppNodeFormState{}
		m.notice = "Сервер добавлен в профиль"
		m.noticeErr = nil
		return m, nil
	case "backspace":
		f.uri = trimLastRune(f.uri)
		m.ppNodeForm = f
		return m, nil
	}

	if add := extractInputText(msg); add != "" {
		f.uri += add
	}
	m.ppNodeForm = f
	return m, nil
}

// --- Форма правила профиля ---

func (m model) handlePPRuleFormKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	f := m.ppRuleForm
	key := msg.String()

	switch key {
	case "esc":
		m.ppRuleForm = ppRuleFormState{}
		return m, nil
	case "up":
		if f.step > 0 {
			f.step--
		}
		m.ppRuleForm = f
		return m, nil
	case "down":
		if f.step < 1 {
			f.step++
		}
		m.ppRuleForm = f
		return m, nil
	case "left":
		f.kind = (f.kind + 2) % 3
		m.ppRuleForm = f
		return m, nil
	case "right":
		f.kind = (f.kind + 1) % 3
		m.ppRuleForm = f
		return m, nil
	case "enter":
		if f.step == 0 {
			f.step = 1
			m.ppRuleForm = f
			return m, nil
		}
		if strings.TrimSpace(f.value) == "" {
			m.noticeErr = apperr.New("ui", "form_url", nil)
			return m, nil
		}
		rule := config.RoutingRule{
			ID:       config.NewID(),
			Name:     ruleKindName(f.kind) + ": " + strings.TrimSpace(f.value),
			Enabled:  true,
			Outbound: "proxy",
		}
		switch f.kind {
		case 0:
			rule.Domains = splitRuleValues(f.value)
		case 1:
			rule.IPs = splitRuleValues(f.value)
		case 2:
			rule.Port = strings.TrimSpace(f.value)
		}
		m.ppOpen.Rules = append(m.ppOpen.Rules, rule)
		m.ppSave()
		m.ppRuleForm = ppRuleFormState{}
		// Аутбаунд нового правила выбирается модальным окном.
		m.ppOutPicker = ppOutPicker{active: true, ruleIdx: len(m.ppOpen.Rules) - 1}
		return m, nil
	case "backspace":
		if f.step == 1 {
			f.value = trimLastRune(f.value)
			m.ppRuleForm = f
			return m, nil
		}
	}

	if f.step == 1 {
		if add := extractInputText(msg); add != "" {
			f.value += add
		}
	}
	m.ppRuleForm = f
	return m, nil
}

func ruleKindName(k int) string {
	switch k {
	case 0:
		return "Домены"
	case 1:
		return "IP"
	default:
		return "Порт"
	}
}

func splitRuleValues(v string) []string {
	parts := strings.FieldsFunc(v, func(r rune) bool {
		return r == ',' || r == ' ' || r == ';'
	})
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// --- Модалка выбора аутбаунда ---

func (m model) handleOutPickerKey(key string) (tea.Model, tea.Cmd) {
	rows := m.ppPickerRows()
	p := m.ppOutPicker
	switch key {
	case "esc":
		m.ppOutPicker = ppOutPicker{}
		return m, nil
	case "up", "k":
		if p.cursor > 0 {
			p.cursor--
		} else if len(rows) > 0 {
			p.cursor = len(rows) - 1
		}
	case "down", "j":
		if p.cursor < len(rows)-1 {
			p.cursor++
		} else {
			p.cursor = 0
		}
	case "enter":
		return m.ppApplyOutbound()
	}
	m.ppOutPicker = p
	return m, nil
}

func (m model) ppApplyOutbound() (tea.Model, tea.Cmd) {
	rows := m.ppPickerRows()
	p := m.ppOutPicker
	if p.cursor < 0 || p.cursor >= len(rows) {
		return m, nil
	}
	row := rows[p.cursor]
	m.ppOutPicker = ppOutPicker{}
	if row.pickIdx < 0 {
		return m, nil
	}
	switch row.groupID {
	case "direct", "block":
		outbound := row.groupID
		if p.ruleIdx >= 0 && p.ruleIdx < len(m.ppOpen.Rules) {
			m.ppOpen.Rules[p.ruleIdx].Outbound = outbound
		}
		m.ppSave()
		return m, nil
	case "sv":
		if row.serverIdx >= 0 {
			outbound := "sv:" + m.ppOpen.Servers[row.serverIdx].ID
			if p.ruleIdx >= 0 && p.ruleIdx < len(m.ppOpen.Rules) {
				m.ppOpen.Rules[p.ruleIdx].Outbound = outbound
			}
			m.ppSave()
		}
	}
	return m, nil
}

// ppPickerRows — строки модалки: direct, block, затем серверы профиля
// (группы подписок, как в глобальном списке).
func (m model) ppPickerRows() []ppRow {
	rows := []ppRow{
		{groupID: "direct", title: "direct", pickIdx: 0},
		{groupID: "block", title: "block", pickIdx: 1},
	}
	pick := 2
	appendServers := func(title string, indices []int) {
		if len(indices) == 0 {
			return
		}
		rows = append(rows, ppRow{isHeader: true,
			title: fmt.Sprintf("%s (%d)", title, len(indices))})
		for _, idx := range indices {
			rows = append(rows, ppRow{groupID: "sv", serverIdx: idx,
				title: m.ppOpen.Servers[idx].Name, pickIdx: pick})
			pick++
		}
	}
	var locals []int
	for i := range m.ppOpen.Servers {
		if m.ppOpen.Servers[i].SubID == "" {
			locals = append(locals, i)
		}
	}
	appendServers("Свои серверы", locals)
	for _, sub := range m.ppOpen.Subscriptions {
		var indices []int
		for i := range m.ppOpen.Servers {
			if m.ppOpen.Servers[i].SubID == sub.ID {
				indices = append(indices, i)
			}
		}
		appendServers(uiutil.Display(sub.Name), indices)
	}
	return rows
}

// --- Список строк профильного экрана ---

func (m model) ppRows() []ppRow {
	if m.ppOpen == nil {
		return nil
	}
	if m.ppTab == 1 {
		return m.ppRuleRows()
	}
	return m.ppServerRows()
}

func (m model) ppServerRows() []ppRow {
	rows := make([]ppRow, 0, len(m.ppOpen.Servers)+len(m.ppOpen.Subscriptions)+1)
	appendGroup := func(groupID, title string, indices []int, info *config.SubInfo) {
		rows = append(rows, ppRow{isHeader: true, groupID: groupID,
			title: fmt.Sprintf("%s (%d)", title, len(indices)), info: info})
		for _, idx := range indices {
			rows = append(rows, ppRow{groupID: groupID, serverIdx: idx,
				title: m.ppOpen.Servers[idx].Name})
		}
	}
	var locals []int
	for i := range m.ppOpen.Servers {
		if m.ppOpen.Servers[i].SubID == "" {
			locals = append(locals, i)
		}
	}
	appendGroup("locals", "Свои серверы", locals, nil)
	for si := range m.ppOpen.Subscriptions {
		sub := &m.ppOpen.Subscriptions[si]
		var indices []int
		for i := range m.ppOpen.Servers {
			if m.ppOpen.Servers[i].SubID == sub.ID {
				indices = append(indices, i)
			}
		}
		appendGroup(sub.ID, uiutil.Display(sub.Name), indices, sub.Info)
	}
	return rows
}

func (m model) ppRuleRows() []ppRow {
	rows := make([]ppRow, 0, len(m.ppOpen.Rules)+1)
	rows = append(rows, ppRow{title: "__enabled__"}) // строка-тумблер
	for i := range m.ppOpen.Rules {
		r := &m.ppOpen.Rules[i]
		cond := ruleCondSummary(r)
		rows = append(rows, ppRow{ruleIdx: i,
			title: fmt.Sprintf("%s — %s → %s", uiutil.Display(r.Name), cond, m.ppOpen.OutboundLabel(*r))})
	}
	return rows
}

func ruleCondSummary(r *config.RoutingRule) string {
	var parts []string
	if len(r.Domains) > 0 {
		parts = append(parts, strings.Join(r.Domains, ", "))
	}
	if len(r.IPs) > 0 {
		parts = append(parts, strings.Join(r.IPs, ", "))
	}
	if r.Port != "" {
		parts = append(parts, "порт "+r.Port)
	}
	if r.Network != "" {
		parts = append(parts, r.Network)
	}
	if len(parts) == 0 {
		return "без условий"
	}
	return strings.Join(parts, " · ")
}

// --- Подключение профиля ---

func (m model) beginConnectProxy(pp config.ProxyProfile, notice string) (tea.Model, tea.Cmd) {
	if m.store.Settings.Mode == config.ModeTUN && osutil.TunRequiresAdmin() {
		daemonDown := m.daemonErr != "" || m.status == nil && m.daemonErr == ""
		if daemonDown || (m.status != nil && !m.status.Elevated) {
			pending := pp
			m.pendingPP = &pending
			m.busy = true
			m.notice = "TUN: подтверди запрос прав администратора (UAC)"
			m.noticeErr = nil
			return m, elevateDaemonCmd(m.sock)
		}
	}
	if m.store.Settings.Mode == config.ModeTUN && !osutil.TunRequiresAdmin() {
		daemonDown := m.daemonErr != "" || m.status == nil && m.daemonErr == ""
		if daemonDown || m.status != nil && !m.status.TunReady {
			pending := pp
			m.pendingPP = &pending
			m.busy = true
			m.notice = "TUN: перезапуск демона с CAP_NET_ADMIN (возможен запрос пароля)…"
			m.noticeErr = nil
			return m, ensureTUNDaemonCmd(m.sock)
		}
	}

	m.busy = true
	m.connecting = true
	m.animGen++
	m.animTick = 0
	m.revealStep = 0
	m.hideStep = 0
	m.pendingReveal = false
	m.notice = notice
	m.noticeErr = nil
	return m, tea.Batch(m.connectProxyCmd(pp), animTickCmd(m.animGen))
}

func (m model) connectProxyCmd(pp config.ProxyProfile) tea.Cmd {
	client := m.client
	storeCopy := *m.store
	mode := storeCopy.Settings.Mode
	tunName := storeCopy.Settings.TUNInterface

	return func() tea.Msg {
		res, err := generator.BuildForProxyProfile(&storeCopy, &pp)
		if err != nil {
			return actionDoneMsg{err: err}
		}

		st, err := client.Start(ipc.StartRequest{
			Profile:   pp.Name,
			ProfileID: "pp:" + pp.ID,
			Mode:      mode,
			TUNName:   tunName,
			SocksAddr: res.SocksAddr,
			HTTPAddr:  res.HTTPAddr,
			Mixed:     res.Mixed,
			ProxyAuth: res.ProxyAuth,
			AssetDir:  res.AssetDir,
			Config:    json.RawMessage(res.Config),
		})
		if err != nil {
			return actionDoneMsg{err: err}
		}
		// Глобальный выбранный сервер (Settings.ActiveProfileID) не меняем:
		// изолированный профиль независим от глобального списка.
		return actionDoneMsg{status: st}
	}
}

// syncProxySubsCmd — обновление всех подписок профиля (UA/HWID — собственные
// значения профиля).
func (m model) syncProxySubsCmd() tea.Cmd {
	pp := *m.ppOpen
	return func() tea.Msg {
		err := syncProxyProfileSubs(&pp)
		return proxySubsDone{err: err, pp: pp}
	}
}

func syncProxyProfileSubs(pp *config.ProxyProfile) error {
	var firstErr error
	for i := range pp.Subscriptions {
		sub := &pp.Subscriptions[i]
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		res, err := parser.FetchSubscription(ctx, sub.URL, parser.FetchOptions{
			UserAgent:   pp.UserAgent,
			SendHWID:    pp.SendHWID,
			HWID:        pp.CustomHWID,
			DeviceOS:    osutil.OSName(),
			DeviceVer:   config.DeviceOSVersion(),
			DeviceModel: config.DeviceModel(),
		})
		cancel()
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if sub.Name == "" && res.Title != "" {
			sub.Name = res.Title
		}
		sub.UpdatedAt = time.Now()
		if res.UserInfo != nil {
			sub.Info = &config.SubInfo{
				Upload:   res.UserInfo.Upload,
				Download: res.UserInfo.Download,
				Total:    res.UserInfo.Total,
				Expire:   res.UserInfo.Expire,
			}
		}
		now := time.Now()
		servers := make([]config.Profile, 0, len(res.Items))
		for _, it := range res.Items {
			servers = append(servers, config.Profile{
				ID:       config.NewID(),
				Name:     it.Name,
				Type:     it.Type,
				Protocol: it.Protocol,
				Address:  it.Address,
				Port:     it.Port,
				URI:      it.URI,
				RawJSON:  it.RawJSON,
				SubID:    sub.ID,
				AddedAt:  now,
			})
		}
		replaceProxySubServers(pp, sub.ID, servers)
	}
	return firstErr
}

func replaceProxySubServers(pp *config.ProxyProfile, subID string, incoming []config.Profile) {
	kept := pp.Servers[:0]
	for _, s := range pp.Servers {
		if s.SubID != subID {
			kept = append(kept, s)
		}
	}
	pp.Servers = append(kept, incoming...)
}

// --- Отрисовка ---

func (m model) renderProfiles(w, h int) string {
	if m.ppForm.active {
		return m.renderPPForm(w, h)
	}
	if m.ppOpen != nil {
		if m.ppOutPicker.active {
			return m.renderOutPicker(w, h)
		}
		if m.ppRuleForm.active {
			return m.renderPPRuleForm(w, h)
		}
		if m.ppSubForm.active {
			return m.renderPPSubForm(w, h)
		}
		if m.ppNodeForm.active {
			return m.renderPPNodeForm(w, h)
		}
		return m.renderPPOpen(w, h)
	}
	return m.renderPPList(w, h)
}

func (m model) renderPPList(w, h int) string {
	if len(m.pps) == 0 {
		return padLines([]string{"", styleMuted.Render("  Профилей пока нет.")}, h)
	}

	lines := make([]string, 0, h)
	end := m.ppOffset + h
	if end > len(m.pps) {
		end = len(m.pps)
	}
	for pos := m.ppOffset; pos < end; pos++ {
		pp := m.pps[pos]
		selected := pos == m.ppCursor
		prefix := "  "
		name := uiutil.Display(pp.Name)
		if selected {
			prefix = styleAccent.Render("▸ ")
			name = styleCursorRow.Render(name)
		}
		meta := fmt.Sprintf("%d серв. · %d прав.", len(pp.Servers), len(pp.Rules))
		line := clipLine(fmt.Sprintf("%s%s%s %s", prefix, m.ppCircle(pp.ID), name,
			styleMuted.Render("("+meta+")")), w)
		if selected {
			line = highlightRow(line, w)
		}
		lines = append(lines, line, "")
	}
	return padLines(lines, h)
}

func (m model) renderPPOpen(w, h int) string {
	tabs := []string{"Сервера", "Правила"}
	var tparts []string
	for i, t := range tabs {
		lbl := fmt.Sprintf("[%d] %s", i+1, t)
		if m.ppTab == i {
			tparts = append(tparts, renderTabActive(lbl))
		} else {
			tparts = append(tparts, styleTabIdle.Render(lbl))
		}
	}

	lines := []string{" " + uiutil.Display(m.ppOpen.Name), " " + strings.Join(tparts, "  "), ""}

	rows := m.ppRows()
	if len(rows) == 0 {
		empty := "  Серверов нет."
		if m.ppTab == 1 {
			empty = "  Правил нет."
		}
		lines = append(lines, styleMuted.Render(empty))
		return padLines(lines, h)
	}

	start := m.ppScrollStart(len(rows), h-4)
	bodyH := h - len(lines) - 1
	end := start + bodyH
	if end > len(rows) {
		end = len(rows)
	}

	ppRunning := m.ppRunning(m.ppOpen.ID)
	for pos := start; pos < end; pos++ {
		row := rows[pos]
		selected := pos == m.ppCursor

		var prefix, text string
		if m.ppTab == 1 && row.ruleIdx == -1 && !row.isHeader {
			tgl := "выкл"
			tglStyle := styleMuted
			if m.ppOpen.RoutingEnabled {
				tgl = "вкл"
				tglStyle = styleAccent
			}
			prefix = "  "
			text = fmt.Sprintf("Правила профиля: %s", tglStyle.Render(tgl))
		} else if row.isHeader {
			arrow := " ▾  "
			prefix := " "
			if selected {
				prefix = styleAccent.Render("┃")
			}
			rightMeta := fmt.Sprintf("[%d]", countGroup(rows, row.groupID))
			if row.info != nil {
				rightMeta = fmt.Sprintf("%s · [%d]", formatSubCompact(row.info), countGroup(rows, row.groupID))
			}
			line := clipLine(fmt.Sprintf("%s%s%s%s", prefix, arrow,
				styleTitle.Render(row.title), styleMuted.Render(" "+rightMeta+" ")), w)
			if selected {
				line = highlightRow(line, w)
			}
			lines = append(lines, line)
			continue
		} else if m.ppTab == 0 {
			mark := "   "
			if row.serverIdx >= 0 && m.ppOpen.ServerActive(m.ppOpen.Servers[row.serverIdx].ID) {
				if ppRunning {
					mark = styleAccent.Render("● ")
				} else {
					mark = styleMuted.Render("○ ")
				}
			}
			prefix = "   "
			if selected {
				prefix = styleAccent.Render("▸ ")
			}
			srv := m.ppOpen.Servers[row.serverIdx]
			name := uiutil.Display(srv.Name)
			if selected {
				name = styleCursorRow.Render(name)
			}
			main := ""
			if row.serverIdx >= 0 && m.ppOpen.Servers[row.serverIdx].ID == m.ppOpen.SelectedServerID {
				main = styleMuted.Render(" · основной")
			}
			text = fmt.Sprintf("%s%s%s", mark, name, main)
		} else {
			prefix = "   "
			if selected {
				prefix = styleAccent.Render("▸ ")
			}
			r := &m.ppOpen.Rules[row.ruleIdx]
			mark := styleMuted.Render("○ ")
			if r.Enabled {
				mark = styleAccent.Render("● ")
			}
			name := uiutil.Display(r.Name)
			if selected {
				name = styleCursorRow.Render(name)
			}
			text = fmt.Sprintf("%s%s → %s", mark, name, m.ppOpen.OutboundLabel(*r))
		}

		line := clipLine(prefix+text, w)
		if selected {
			line = highlightRow(line, w)
		}
		lines = append(lines, line)
	}
	return padLines(lines, h)
}

func countGroup(rows []ppRow, groupID string) int {
	n := 0
	for _, r := range rows {
		if !r.isHeader && r.groupID == groupID {
			n++
		}
	}
	return n
}

// renderBoxForm — окно формы в стиле добавления подписки: рамка с заголовком
// внутри, поля, короткая подсказка внизу.
func renderBoxForm(w, h int, title string, rows []string, hint string) string {
	innerW := maxInt(20, w-4)
	box := renderBox(" ", rows, w)
	boxLines := strings.Split(box, "\n")
	if len(boxLines) > 2 {
		hdr := styleTitle.Render(title)
		pad := maxInt(0, innerW-termWidth(hdr))
		bdr := lipgloss.NewStyle().Foreground(colorBorder).Render("│")
		boxLines[1] = bdr + " " + hdr + strings.Repeat(" ", pad) + " " + bdr
	}
	lines := append([]string{""}, boxLines...)
	if hint != "" {
		lines = append(lines, "", clipLine(styleMuted.Render(hint), w))
	}
	return padLines(lines, h)
}

func (m model) renderOutPicker(w, h int) string {
	rows := m.ppPickerRows()
	innerW := maxInt(24, w-4)

	var body []string
	for i, row := range rows {
		if row.isHeader {
			body = append(body, styleMuted.Render("  "+row.title))
			continue
		}
		prefix := "  "
		name := uiutil.Display(row.title)
		if i == m.ppOutPicker.cursor {
			prefix = styleAccent.Render("▸ ")
			name = styleCursorRow.Render(name)
		}
		line := clipLine(fmt.Sprintf("%s%s", prefix, name), innerW)
		if i == m.ppOutPicker.cursor {
			line = highlightRow(line, innerW)
		}
		body = append(body, line)
	}
	return renderBoxForm(w, h, "Аутбаунд правила", body, "")
}

func (m model) renderPPForm(w, h int) string {
	innerW := maxInt(20, w-4)
	bar := styleAccent.Render("█")
	f := m.ppForm

	nameVal := fieldValue(f.name, f.namePasted)
	uaVal := fieldValue(f.ua, f.uaPasted)
	hwidVal := fieldValue(f.customHWID, f.hwidPasted)
	if f.step == 0 {
		nameVal += bar
	}
	if f.step == 1 {
		uaVal += bar
	}
	if f.step == 3 {
		hwidVal += bar
	}

	var rows []string
	rows = append(rows, wrapField("1. Название", nameVal, f.step == 0, innerW)...)
	rows = append(rows, wrapField("2. User-Agent", uaVal, f.step == 1, innerW)...)
	rows = append(rows, renderFormField("3. HWID (←/→)", "["+onOffLabel(f.sendHWID)+"]", f.step == 2, innerW))
	rows = append(rows, wrapField("4. Свой HWID", hwidVal, f.step == 3, innerW)...)
	return renderBoxForm(w, h, "Новый профиль прокси", rows, "  ↑↓ поля · Enter — далее / создать · Esc")
}

func (m model) renderPPSubForm(w, h int) string {
	innerW := maxInt(20, w-4)
	bar := styleAccent.Render("█")
	f := m.ppSubForm

	urlVal := fieldValue(f.url, f.urlPasted)
	nameVal := sanitizeInput(f.name)
	if f.step == 0 {
		urlVal += bar
	}
	if f.step == 1 {
		nameVal += bar
	}

	var rows []string
	rows = append(rows, wrapField("1. Ссылка или подписка", urlVal, f.step == 0, innerW)...)
	rows = append(rows, wrapField("2. Имя (опц.)", nameVal, f.step == 1, innerW)...)

	ua := m.ppOpen.UserAgent
	if ua == "" {
		ua = "по умолчанию"
	}
	hwid := "выкл"
	if m.ppOpen.SendHWID {
		hwid = m.ppOpen.CustomHWID
		if hwid == "" {
			hwid = "авто"
		}
	}
	rows = append(rows, "", styleMuted.Render(fmt.Sprintf("   UA: %s · HWID: %s", ua, hwid)))
	return renderBoxForm(w, h, "Подписка профиля "+uiutil.Display(m.ppOpen.Name), rows, "  ↑↓ поля · Enter — далее / добавить · Esc")
}

func (m model) renderPPNodeForm(w, h int) string {
	innerW := maxInt(20, w-4)
	bar := styleAccent.Render("█")
	val := fieldValue(m.ppNodeForm.uri, m.ppNodeForm.pasted)
	if runes := []rune(val); len(runes) > 220 {
		val = "…" + string(runes[len(runes)-220:])
	}
	rows := wrapField("Ссылка (vless://, hy2:// …)", val+bar, true, innerW)
	return renderBoxForm(w, h, "Сервер в профиль", rows, "  Enter — добавить · Esc")
}

func (m model) renderPPRuleForm(w, h int) string {
	innerW := maxInt(20, w-4)
	bar := styleAccent.Render("█")
	f := m.ppRuleForm

	valVal := fieldValue(f.value, f.valuePasted)
	if f.step == 1 {
		valVal += bar
	}

	var rows []string
	rows = append(rows, renderFormField("1. Тип (←/→)", "["+ruleKindName(f.kind)+"]", f.step == 0, innerW))
	rows = append(rows, wrapField("2. Значения (через запятую)", valVal, f.step == 1, innerW)...)
	return renderBoxForm(w, h, "Новое правило профиля", rows, "  ←→ тип · ↑↓ поля · Enter — далее · Esc")
}
