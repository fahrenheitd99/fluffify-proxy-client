package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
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

// ppFormState — форма создания и редактирования изолированного профиля:
// имя, User-Agent и HWID принадлежат профилю и не берутся из глобальных
// настроек. Все поля видны одновременно, курсор ходит по ним ↑↓.
type ppFormState struct {
	active bool
	step   int // 0=имя, 1=UA, 2=HWID (текст)
	name   string
	ua     string
	hwid   string
	editID string // "" — создание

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

// ppRuleFormState — форма правила профиля: полный аналог глобальной
// ruleFormState (название / JSON-импорт / тип / значения / действие).
type ppRuleFormState struct {
	active    bool
	editIdx   int // -1 = новое правило, >= 0 = редактирование
	step      int
	name      string
	matchType int
	value     string
	out       string // аутбаунд: direct / block / sv:<id> (proxy — только из импорта)
	jsonRules string
	// jsonPasted — поле JSON заполнено вставкой: показываем заглушку.
	jsonPasted  bool
	valuePasted bool
}

func (f ppRuleFormState) steps() (typeStep, valueStep, outStep, maxStep int) {
	if f.editIdx < 0 {
		return 2, 3, 4, 4
	}
	return 1, 2, 3, 3
}

// Виды пунктов сквозного списка открытого профиля.
const (
	ppPtName     = iota // Название
	ppPtUA              // User-Agent
	ppPtHWID            // HWID (текст, пусто = выкл)
	ppPtSec             // вход в секцию: sub = ppSecServers | ppSecRules
	ppPtGroupHdr        // заголовок группы серверов
	ppPtServer          // сервер профиля
	ppPtRule            // правило
	ppPtPrevSub         // имя подписки в превью бокса «Сервера» (обзор)
)

// Секции открытого профиля.
const (
	ppSecOverview = 0 // боксы: Параметры / Сервера / Правила
	ppSecServers  = 1 // список серверов с полным управлением
	ppSecRules    = 2 // список правил с полным управлением
)

type ppLine struct {
	kind  int
	sub   int    // serverIdx / ruleIdx
	gid   string // groupID для ppPtGroupHdr (collapse)
	title string
	info  *config.SubInfo
}

// proxySubsDone — завершение фонового обновления подписок профиля.
type proxySubsDone struct {
	err error
	pp  config.ProxyProfile
}

// ppPrevRow — строка превью бокса: текст и пункт сквозного списка (−1 — не пункт).
type ppPrevRow struct {
	line  string
	point int
}

// ppPrevRowLines — только тексты строк для renderBox.
func ppPrevRowLines(rows []ppPrevRow) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.line)
	}
	return out
}

type ppRLine struct {
	line  string
	point int // индекс пункта в ppFlat() или -1
	sec   int // к какой секции относится строка (0/1/2) — для мыши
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

// ppInForm — открыт ли какой-то модальный ввод профильного экрана.
func (m model) ppInForm() bool {
	if m.ppForm.active {
		return true
	}
	if m.ppOpen == nil {
		return false
	}
	return m.ppOutPicker.active || m.ppRuleForm.active || m.ppSubForm.active || m.ppNodeForm.active
}

// ppSlotOf — слот действия в цикле ←/→: 0=direct, 1=block, 2=сервер
// (выбор через модальное окно аутбаунда). Абстрактного «proxy» в цикле
// нет: вместо него выбирается конкретный сервер профиля.
func ppSlotOf(out string) int {
	switch {
	case strings.HasPrefix(out, "sv:"):
		return 2
	case out == "block":
		return 1
	default:
		return 0
	}
}

// ppOutName — имя сервера по ссылке sv:<id> ("" если не найден).
func (m model) ppOutName(out string) string {
	if !strings.HasPrefix(out, "sv:") || m.ppOpen == nil {
		return ""
	}
	id := strings.TrimPrefix(out, "sv:")
	for _, s := range m.ppOpen.Servers {
		if s.ID == id {
			return uiutil.Display(s.Name)
		}
	}
	return ""
}

// ppOutboundLabel — метка действия для формы и notices.
func (m model) ppOutboundLabel(out string) string {
	switch {
	case out == "direct":
		return "DIRECT"
	case out == "block":
		return "BLOCK"
	case strings.HasPrefix(out, "sv:"):
		if name := m.ppOutName(out); name != "" {
			return "PRX · " + name
		}
		return "PRX · сервер не найден, перезадай"
	default:
		return "неизвестный аутбаунд, перезадай"
	}
}

// ppOutPickerState — модальное окно выбора аутбаунда правила: direct,
// block и собственные серверы профиля.
type ppOutPickerState struct {
	active   bool
	fromForm bool // выбор идёт из формы правила (а не из списка)
	ruleIdx  int  // индекс правила в ppOpen.Rules (из списка)
	cursor   int
	scroll   int // окно прокрутки (модалка может не влезать)
	hover    int // строка под курсором мыши (подсветка заголовков групп; -1)

}

// ppPickerRows — строки модалки: direct, block, затем серверы профиля
// по группам.
func (m model) ppPickerRows() []ppPickerRow {
	rows := []ppPickerRow{
		{out: "direct", label: "Direct"},
		{out: "block", label: "Block"},
	}
	for _, g := range m.ppGroups() {
		rows = append(rows, ppPickerRow{isHeader: true, gid: g.gid,
			title: g.title, info: g.info, count: len(g.indices)})
		if m.ppCollapsed[g.gid] {
			continue
		}
		for _, idx := range g.indices {
			rows = append(rows, ppPickerRow{out: "sv:" + m.ppOpen.Servers[idx].ID,
				label: uiutil.Display(m.ppOpen.Servers[idx].Name)})
		}
	}
	return rows
}

type ppPickerRow struct {
	out      string
	isHeader bool
	gid      string // groupID заголовка (для сворачивания)
	label    string
	title    string // данные цветного заголовка группы
	info     *config.SubInfo
	count    int
}

// ppPickerOut — текущее значение аутбаунда, подсвечиваемое в модалке.
func (m model) ppPickerOut() string {
	if m.ppOutPicker.fromForm {
		return m.ppRuleForm.out
	}
	if m.ppOpen != nil && m.ppOutPicker.ruleIdx >= 0 && m.ppOutPicker.ruleIdx < len(m.ppOpen.Rules) {
		return m.ppOpen.Rules[m.ppOutPicker.ruleIdx].Outbound
	}
	return ""
}

// ppOpenOutPicker — открыть модалку на текущем выборе.
func (m *model) ppOpenOutPicker(ruleIdx int, fromForm bool) {
	m.ppOutPicker = ppOutPickerState{active: true, fromForm: fromForm, ruleIdx: ruleIdx, hover: -1}
	cur := m.ppPickerOut()
	rows := m.ppPickerRows()
	for i, r := range rows {
		if !r.isHeader && r.out == cur {
			m.ppOutPicker.cursor = i
			break
		}
	}
	maxVis := m.ppPickerMaxVisible(maxInt(10, m.listHeight()))
	if m.ppOutPicker.cursor >= maxVis {
		m.ppOutPicker.scroll = m.ppOutPicker.cursor - maxVis + 1
	}
}

// ppApplyOutbound — применить выбор модалки. Если профиль запущен —
// переподключение, чтобы новый аутбаунд попал в конфиг сразу.
func (m *model) ppApplyOutbound(out string) tea.Cmd {
	defer func() { m.ppOutPicker = ppOutPickerState{} }()
	if m.ppOutPicker.fromForm {
		m.ppRuleForm.out = out
		return nil
	}
	if m.ppOpen != nil && m.ppOutPicker.ruleIdx >= 0 && m.ppOutPicker.ruleIdx < len(m.ppOpen.Rules) {
		m.ppOpen.Rules[m.ppOutPicker.ruleIdx].Outbound = out
		m.ppSave()
		m.notice = "Действие: " + m.ppOutboundLabel(out)
		m.noticeErr = nil
		if m.ppRunning(m.ppOpen.ID) {
			_, cmd := m.beginConnectProxy(*m.ppOpen, "Переподключение профиля…")
			return cmd
		}
	}
	return nil
}

// handlePPOutPickerKey — клавиатура модалки аутбаунда.
// ppPickerMaxVisible — сколько строк модалки аутбаунда влезает на экран.
func (m model) ppPickerMaxVisible(bodyH int) int {
	return clampInt(bodyH-8, 3, 24)
}

func (m model) handlePPOutPickerKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	maxVis := m.ppPickerMaxVisible(maxInt(10, m.listHeight()))
	switch msg.String() {
	case "esc":
		m.ppOutPicker = ppOutPickerState{}
		return m, nil
	case "p", "P":
		return m.ppPingPickerCmd()
	case "up", "k":
		if m.ppOutPicker.cursor > 0 {
			m.ppOutPicker.cursor--
		}
		if m.ppOutPicker.cursor < m.ppOutPicker.scroll {
			m.ppOutPicker.scroll = m.ppOutPicker.cursor
		}
	case "down", "j":
		rows := m.ppPickerRows()
		if m.ppOutPicker.cursor < len(rows)-1 {
			m.ppOutPicker.cursor++
		}
		if m.ppOutPicker.cursor >= m.ppOutPicker.scroll+maxVis {
			m.ppOutPicker.scroll = m.ppOutPicker.cursor - maxVis + 1
		}
	case "enter":
		rows := m.ppPickerRows()
		if m.ppOutPicker.cursor < 0 || m.ppOutPicker.cursor >= len(rows) {
			return m, nil
		}
		r := rows[m.ppOutPicker.cursor]
		if r.isHeader {
			// Заголовок группы — свернуть/развернуть.
			m.ppCollapsed[r.gid] = !m.ppCollapsed[r.gid]
			return m, nil
		}
		return m, m.ppApplyOutbound(r.out)
	}
	return m, nil
}

// ppStepOutbound — шаг цикла действия ←/→ по слотам direct / block /
// сервер. Возвращает true, если нужен выбор сервера (открывается модалка).
// Абстрактный proxy в цикле отсутствует: слот «сервер» открывает окно
// выбора конкретного аутбаунда.
func (m *model) ppStepOutbound(ruleIdx int, fromForm bool, forward bool) bool {
	var cur string
	if fromForm {
		cur = m.ppRuleForm.out
	} else if m.ppOpen != nil && ruleIdx >= 0 && ruleIdx < len(m.ppOpen.Rules) {
		cur = m.ppOpen.Rules[ruleIdx].Outbound
	}
	_ = ruleIdx
	slot := ppSlotOf(cur)
	next := (slot + 1) % 3
	if !forward {
		next = (slot + 2) % 3
	}
	if next < 2 {
		out := "direct"
		if next == 1 {
			out = "block"
		}
		if fromForm {
			m.ppRuleForm.out = out
			m.notice = "Действие: " + m.ppOutboundLabel(out)
			m.noticeErr = nil
		} else if ruleIdx >= 0 {
			m.ppOpen.Rules[ruleIdx].Outbound = out
			m.ppSave()
			m.notice = "Действие: " + m.ppOutboundLabel(out)
			m.noticeErr = nil
		}
		return false
	}
	m.ppOpenOutPicker(ruleIdx, fromForm)
	return true
}

// ppBadge — бейдж действия в списке правил: DIR/BLK как в глобальном
// роутинге, PRX — для ссылок на серверы профиля; осиротевшая ссылка
// (сервер удалён) помечается ⚠ — правило нужно перезадать. Мусорные
// теги старых версий ("proxy" и пр.) тоже помечаются ⚠.
func ppBadge(out string, pp *config.ProxyProfile) string {
	switch out {
	case "direct", "block":
		return formatOutboundBadge(out)
	}
	if strings.HasPrefix(out, "sv:") {
		id := strings.TrimPrefix(out, "sv:")
		for i := range pp.Servers {
			if pp.Servers[i].ID == id {
				return styleAccent.Render("PRX")
			}
		}
		return styleYellow.Render("PRX·⚠")
	}
	return styleYellow.Render("OUT·⚠")
}

// --- Сквозной список пунктов открытого профиля ---

// ppFirstItemIdx — первый пункт секции, не заголовок группы.
func (m model) ppFirstItemIdx() int {
	for i, ln := range m.ppFlat() {
		if ln.kind != ppPtGroupHdr {
			return i
		}
	}
	return 0
}

// ppOverviewEntryIdx — позиция строки-входа секции в обзорном списке:
// Параметры (0..2), затем вход «Сервера» и вход «Правила».
func (m model) ppOverviewEntryIdx(sec int) int {
	n := len(m.ppFlatParams())
	if sec == ppSecRules {
		return n + 1 + len(m.ppPreviewGroups())
	}
	return n
}

func (m model) ppFlat() []ppLine {
	pp := m.ppOpen
	if pp == nil {
		return nil
	}
	switch m.ppSection {
	case ppSecServers:
		return m.ppFlatServers()
	case ppSecRules:
		return m.ppFlatRules()
	}
	// Обзор: Параметры + вход «Сервера» + имена подписок превью + вход «Правила».
	fl := append(m.ppFlatParams(), ppLine{kind: ppPtSec, sub: ppSecServers})
	for _, g := range m.ppPreviewGroups() {
		fl = append(fl, ppLine{kind: ppPtPrevSub, gid: g.gid})
	}
	return append(fl, ppLine{kind: ppPtSec, sub: ppSecRules})
}

func (m model) ppFlatParams() []ppLine {
	return []ppLine{
		{kind: ppPtName},
		{kind: ppPtUA},
		{kind: ppPtHWID},
	}
}

// ppGroupRows — группы серверов (свои + подписки): groupID, заголовок,
// инфо и индексы серверов. Используется списком секции и превью.
type ppGroup struct {
	gid     string
	title   string
	info    *config.SubInfo
	indices []int
}

// ppPreviewGroups — группы-подписки для превью бокса «Сервера»: только
// импортированные подписки, локальные «Ноды» в превью не показываются.
func (m model) ppPreviewGroups() []ppGroup {
	var out []ppGroup
	for _, g := range m.ppGroups() {
		if g.gid == "local" {
			continue
		}
		out = append(out, g)
	}
	return out
}

func (m model) ppGroups() []ppGroup {
	pp := m.ppOpen
	if pp == nil {
		return nil
	}
	var groups []ppGroup
	var locals []int
	for i := range pp.Servers {
		if pp.Servers[i].SubID == "" {
			locals = append(locals, i)
		}
	}
	if len(locals) > 0 {
		groups = append(groups, ppGroup{gid: "local", title: "Ноды", indices: locals})
	}
	for si := range pp.Subscriptions {
		sub := &pp.Subscriptions[si]
		var indices []int
		for i := range pp.Servers {
			if pp.Servers[i].SubID == sub.ID {
				indices = append(indices, i)
			}
		}
		if len(indices) > 0 {
			groups = append(groups, ppGroup{gid: sub.ID, title: uiutil.Display(sub.Name), info: sub.Info, indices: indices})
		}
	}
	return groups
}

// ppFlatServers — пункты секции «Сервера»: заголовки групп + серверы
// (свёрнутые группы пропускаются).
func (m model) ppFlatServers() []ppLine {
	pp := m.ppOpen
	flat := make([]ppLine, 0, len(pp.Servers)+len(m.ppGroups()))
	for _, g := range m.ppGroups() {
		flat = append(flat, ppLine{kind: ppPtGroupHdr, gid: g.gid,
			title: g.title, info: g.info, sub: len(g.indices)})
		if m.ppCollapsed[g.gid] {
			continue
		}
		for _, idx := range g.indices {
			flat = append(flat, ppLine{kind: ppPtServer, sub: idx})
		}
	}
	return flat
}

// ppFlatRules — пункты секции «Правила».
func (m model) ppFlatRules() []ppLine {
	pp := m.ppOpen
	flat := make([]ppLine, 0, len(pp.Rules))
	for i := range pp.Rules {
		flat = append(flat, ppLine{kind: ppPtRule, sub: i})
	}
	return flat
}

// ppServerInRules — задействован ли сервер во включённых правилах профиля
// (ссылка "sv:<id>"). Активных серверов может быть несколько — по одному
// на каждое правило.
func (m model) ppServerInRules(pp *config.ProxyProfile, id string) bool {
	for _, r := range pp.Rules {
		if r.Enabled && r.Outbound == "sv:"+id {
			return true
		}
	}
	return false
}

// ppServerMark — точка перед сервером как в глобальном списке: ● акцентом
// у подключённой (основной при запущенном профиле), серый ○ у последней
// выбранной (когда профиль не запущен), у остальных — пусто.
// Кружок автоматический и руками не переключается: помечены только
// серверы, задействованные во включённых правилах. Основной (дефолтный)
// сервер без правил остаётся серым — он виден подписью в правилах.
func (m model) ppServerMark(idx int) string {
	pp := m.ppOpen
	if !m.ppServerInRules(pp, pp.Servers[idx].ID) {
		return "  "
	}
	if m.ppRunning(pp.ID) {
		return styleAccent.Render("● ")
	}
	return styleMuted.Render("○ ")
}

// ppSyncScroll — подгоняет окно прокрутки открытого профиля так, чтобы
// курсорный пункт был виден.
func (m *model) ppSyncScroll() {
	_, body, _, avail := m.ppOpenLayout(m.width, maxInt(6, m.listHeight()))
	selPos := 0
	for i, l := range body {
		if l.point == m.ppCursor {
			selPos = i
			break
		}
	}
	maxStart := maxInt(0, len(body)-avail)
	switch {
	case selPos < m.ppScroll:
		m.ppScroll = selPos
	case selPos >= m.ppScroll+avail:
		m.ppScroll = selPos - avail + 1
	}
	m.ppScroll = clampInt(m.ppScroll, 0, maxStart)
}

// --- Клавиатура: вкладка «Профили прокси» ---

func (m model) handleProfilesKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.ppForm.active {
		return m.handlePPFormKey(msg)
	}
	if m.ppOpen != nil {
		if m.ppOutPicker.active {
			return m.handlePPOutPickerKey(msg)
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
		return m.handlePPOpenKey(msg)
	}
	return m.handlePPListKey(msg.String())
}

func (m model) handlePPListKey(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "up", "k":
		if m.ppListCursor > 0 {
			m.ppListCursor--
		} else if len(m.pps) > 0 {
			m.ppListCursor = len(m.pps) - 1
		}
	case "down", "j":
		if m.ppListCursor < len(m.pps)-1 {
			m.ppListCursor++
		} else {
			m.ppListCursor = 0
		}
	case "a":
		m.ppForm = ppFormState{active: true}
	case "enter", "e":
		if m.ppListCursor >= 0 && m.ppListCursor < len(m.pps) {
			pp := m.pps[m.ppListCursor]
			m.ppOpen = &pp
			m.ppCursor = 0
			m.ppSection = ppSecOverview
			m.ppScroll = 0
			m.notice = ""
			m.noticeErr = nil
		}
	case "ctrl+enter":
		if m.ppListCursor >= 0 && m.ppListCursor < len(m.pps) {
			pp := m.pps[m.ppListCursor]
			if m.ppRunning(pp.ID) {
				return m.beginDisconnect()
			}
			return m.beginConnectProxy(pp, "Подключение профиля…")
		}
	case "d":
		if m.ppListCursor >= 0 && m.ppListCursor < len(m.pps) {
			pp := m.pps[m.ppListCursor]
			if m.ppRunning(pp.ID) {
				return m.beginDisconnect()
			}
			if err := config.DeleteProxyProfile(pp.ID); err != nil {
				m.noticeErr = apperr.New("ui", "pp_delete_failed", err)
				return m, nil
			}
			m.refreshPPs()
			if m.ppListCursor >= len(m.pps) {
				m.ppListCursor = maxInt(0, len(m.pps)-1)
			}
			m.notice = "Профиль удалён"
			m.noticeErr = nil
		}
	}
	return m, nil
}

// ppEditForm — форма настроек профиля с предзаполнением.
func (m model) ppEditForm(step int) ppFormState {
	pp := m.ppOpen
	return ppFormState{
		active: true,
		step:   step,
		name:   pp.Name,
		ua:     pp.UserAgent,
		hwid:   pp.HWID,
		editID: pp.ID,
	}
}

func (m model) handlePPOpenKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	flat := m.ppFlat()
	pp := m.ppOpen

	if len(flat) == 0 {
		// Пустая секция: навигации нет, работают esc/добавление/старт.
		switch key {
		case "esc", "backspace":
			sec := m.ppSection
			m.ppSection = ppSecOverview
			m.ppCursor = m.ppOverviewEntryIdx(sec)
			m.ppScroll = 0
		case "a":
			if m.ppSection == ppSecRules {
				m.ppRuleForm = ppRuleFormState{active: true, editIdx: -1, out: "direct"}
			} else if m.ppSection == ppSecServers {
				m.ppSubForm = ppSubFormState{active: true}
			}
		case "n":
			if m.ppSection == ppSecServers {
				m.ppNodeForm = ppNodeFormState{active: true}
			}
		}
		return m, nil
	}

	cur := m.ppCursor
	if cur < 0 || cur >= len(flat) {
		cur = 0
	}
	line := flat[cur]

	switch key {
	case "esc", "backspace":
		if m.ppSection != ppSecOverview {
			// Из секции — назад в обзор профиля; курсор на строке-входе секции.
			sec := m.ppSection
			m.ppSection = ppSecOverview
			m.ppCursor = m.ppOverviewEntryIdx(sec)
			m.ppScroll = 0
			return m, nil
		}
		m.ppSave()
		m.ppOpen = nil
		return m, nil
	case "up", "k":
		if cur > 0 {
			m.ppCursor = cur - 1
		} else {
			m.ppCursor = len(flat) - 1
		}
		m.ppSyncScroll()
	case "down", "j":
		if cur < len(flat)-1 {
			m.ppCursor = cur + 1
		} else {
			m.ppCursor = 0
		}
		m.ppSyncScroll()
	case "ctrl+enter":
		// Вкл/выкл профиля — только Ctrl+Enter или клик по индикатору.
		if m.ppRunning(pp.ID) {
			return m.beginDisconnect()
		}
		return m.beginConnectProxy(*pp, "Подключение профиля…")
	case "enter", "e":
		switch line.kind {
		case ppPtName:
			m.ppForm = m.ppEditForm(0)
		case ppPtUA:
			m.ppForm = m.ppEditForm(1)
		case ppPtHWID:
			m.ppForm = m.ppEditForm(2)
		case ppPtSec:
			m.ppSection = line.sub
			m.ppCursor = m.ppFirstItemIdx()
			m.ppScroll = 0
		case ppPtGroupHdr:
			// Enter на заголовке группы — свернуть/развернуть её список.
			m.ppCollapsed[line.gid] = !m.ppCollapsed[line.gid]
			m.ppSyncScroll()
			return m, nil
		case ppPtPrevSub:
			// Имя подписки в превью бокса «Сервера»: Enter — обновить её.
			m.notice = "Обновляю подписку…"
			m.noticeErr = nil
			return m, m.syncOneSubCmd(line.gid)
		case ppPtServer:
			// Сервер — просто аутбаунд: направление задаётся правилами.
			// Ручного выбора «основного» в профиле нет и кружок руками
			// не переключается.
		case ppPtRule:
			m.ppRuleForm = m.ppRuleFromExisting(line.sub, pp.Rules[line.sub])
		}
		return m, nil
	case " ", "left", "right", "h", "l":
		if line.kind == ppPtGroupHdr && key == " " {
			m.ppCollapsed[line.gid] = !m.ppCollapsed[line.gid]
			m.ppSyncScroll()
			return m, nil
		}
		if line.kind == ppPtSec && key == " " && line.sub == ppSecRules {
			// Space на заголовке бокса «Правила» — свернуть/развернуть превью
			// (бокс «Сервера» несворачиваем).
			m.ppPrevColl[line.sub] = !m.ppPrevColl[line.sub]
			return m, nil
		}
		if line.kind == ppPtRule {
			// Смена действия ←/→ — как в глобальном роутинге, но цикл
			// включает и собственные серверы профиля; сервер выбирается
			// в модальном окне аутбаунда.
			if key == " " {
				pp.Rules[line.sub].Enabled = !pp.Rules[line.sub].Enabled
				m.ppSave()
				m.notice = "Правило: " + onOffLabel(pp.Rules[line.sub].Enabled)
				m.noticeErr = nil
				if m.ppRunning(pp.ID) {
					return m.beginConnectProxy(*pp, "Переподключение профиля…")
				}
				return m, nil
			}
			fwd := key == "right" || key == "l"
			if m.ppStepOutbound(line.sub, false, fwd) {
				return m, nil // открыта модалка выбора сервера
			}
		}
		return m, nil
	case "o":
		if line.kind == ppPtRule {
			if m.ppStepOutbound(line.sub, false, true) {
				return m, nil
			}
		}
	case "shift+up", "ctrl+up", "K":
		if line.kind == ppPtRule && line.sub > 0 {
			pp.Rules[line.sub-1], pp.Rules[line.sub] = pp.Rules[line.sub], pp.Rules[line.sub-1]
			m.ppCursor--
			m.ppSave()
			m.ppSyncScroll()
			m.notice = "Поднято: " + pp.Rules[line.sub-1].Name
			m.noticeErr = nil
			if m.ppRunning(pp.ID) {
				return m.beginConnectProxy(*pp, "Переподключение профиля…")
			}
		}
	case "shift+down", "ctrl+down", "J":
		if line.kind == ppPtRule && line.sub < len(pp.Rules)-1 {
			pp.Rules[line.sub+1], pp.Rules[line.sub] = pp.Rules[line.sub], pp.Rules[line.sub+1]
			m.ppCursor++
			m.ppSave()
			m.ppSyncScroll()
			m.notice = "Опущено: " + pp.Rules[line.sub+1].Name
			m.noticeErr = nil
			if m.ppRunning(pp.ID) {
				return m.beginConnectProxy(*pp, "Переподключение профиля…")
			}
		}
	case "a":
		if line.kind == ppPtRule || m.ppSection == ppSecRules {
			m.ppRuleForm = ppRuleFormState{active: true, editIdx: -1, out: "direct"}
		} else {
			m.ppSubForm = ppSubFormState{active: true}
		}
	case "n":
		if m.ppSection != ppSecRules {
			m.ppNodeForm = ppNodeFormState{active: true}
		}
	case "r", "u", "U":
		if len(pp.Subscriptions) > 0 && m.ppSection != ppSecRules {
			return m, m.syncProxySubsCmd()
		}
	case "p", "P":
		// Пинг серверов профиля — как в глобальном списке серверов:
		// p — выделенный, P — все. Способ и настройки — глобальные.
		if m.ppOutPicker.active || m.ppSection == ppSecRules {
			return m, nil
		}
		if key == "p" && line.kind == ppPtServer {
			sv := pp.Servers[line.sub]
			return m.ppPingNodes([]ppPingItem{{svID: "sv:" + sv.ID, prof: sv}})
		}
		if key == "P" {
			items := make([]ppPingItem, 0, len(pp.Servers))
			for _, srv := range pp.Servers {
				items = append(items, ppPingItem{svID: "sv:" + srv.ID, prof: srv})
			}
			return m.ppPingNodes(items)
		}
		return m, nil
	case "d":
		switch line.kind {
		case ppPtServer:
			return m.ppDeleteServer(line.sub)
		case ppPtRule:
			pp.Rules = append(pp.Rules[:line.sub], pp.Rules[line.sub+1:]...)
			m.ppSave()
			if m.ppCursor >= len(flat)-1 {
				m.ppCursor = maxInt(0, len(flat)-2)
			}
			m.ppSyncScroll()
			if m.ppRunning(pp.ID) {
				return m.beginConnectProxy(*pp, "Переподключение профиля…")
			}
		}
	}
	return m, nil
}

func (m model) ppDeleteServer(idx int) (tea.Model, tea.Cmd) {
	pp := m.ppOpen
	pp.Servers = append(pp.Servers[:idx], pp.Servers[idx+1:]...)
	// Правила, ссылающиеся на удалённый сервер, остаются осиротевшими:
	// в конфиг они не попадают, в списке виден бейдж ⚠ — юзер перезадает
	// аутбаунд сам. Молчаливо не подменяем их несуществующим тегом.
	m.ppSave()
	if m.ppCursor >= len(m.ppFlat()) {
		m.ppCursor = maxInt(0, len(m.ppFlat())-1)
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
		if f.step < 2 {
			f.step++
		}
		m.ppForm = f
		return m, nil
	case "enter":
		if f.step == 0 && strings.TrimSpace(f.name) == "" {
			m.noticeErr = apperr.New("ui", "form_url", nil)
			return m, nil
		}
		if f.step < 2 {
			f.step++
			m.ppForm = f
			return m, nil
		}
		m.ppSaveForm(f)
		m.ppForm = ppFormState{}
		m.notice = "Профиль сохранён"
		m.noticeErr = nil
		return m, nil
	case "backspace":
		switch f.step {
		case 0:
			f.name = trimLastRune(f.name)
		case 1:
			f.ua = trimLastRune(f.ua)
		case 2:
			f.hwid = trimLastRune(f.hwid)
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
		case 2:
			f.hwid += add
		}
	}
	m.ppForm = f
	return m, nil
}

func (m *model) ppSaveForm(f ppFormState) {
	if f.editID == "" {
		pp := config.ProxyProfile{
			ID:        config.NewID(),
			Name:      strings.TrimSpace(f.name),
			UserAgent: strings.TrimSpace(f.ua),
			HWID:      strings.TrimSpace(f.hwid),
		}
		_ = config.SaveProxyProfile(&pp)
	} else {
		for i := range m.pps {
			if m.pps[i].ID == f.editID {
				m.pps[i].Name = strings.TrimSpace(f.name)
				m.pps[i].UserAgent = strings.TrimSpace(f.ua)
				m.pps[i].HWID = strings.TrimSpace(f.hwid)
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
			ID:        config.NewID(),
			Name:      strings.TrimSpace(f.name),
			URL:       strings.TrimSpace(f.url),
			UserAgent: m.ppOpen.UserAgent,
			SendHWID:  m.ppOpen.HWID != "",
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

// --- Форма правила профиля (аналог глобальной) ---

func (m model) handlePPRuleFormKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	f := m.ppRuleForm
	key := msg.String()
	isNew := f.editIdx < 0
	typeStep, valueStep, outStep, maxStep := f.steps()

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
		if f.step < maxStep {
			f.step++
		}
		m.ppRuleForm = f
		return m, nil
	case "ctrl+s":
		return m.ppCommitRuleForm()
	case "enter":
		if f.step < maxStep {
			// Значения обязательны только при ручном вводе — с заполненным
			// JSON поле значений можно пропустить целиком.
			if f.step == valueStep && strings.TrimSpace(f.value) == "" &&
				strings.TrimSpace(f.jsonRules) == "" {
				m.noticeErr = apperr.New("ui", "form_value", nil)
				return m, nil
			}
			f.step++
			m.ppRuleForm = f
			return m, nil
		}
		// Enter на шаге «Действие» — модалка выбора аутбаунда (direct /
		// block / конкретный сервер), как при выборе действия в списке.
		if f.step == outStep {
			m.ppOpenOutPicker(f.editIdx, true)
			return m, nil
		}
		return m.ppCommitRuleForm()
	case "tab", "right":
		if f.step == typeStep {
			f.matchType = (f.matchType + 1) % len(ruleFieldTypes)
		}
	case "shift+tab", "left":
		if f.step == typeStep {
			f.matchType = (f.matchType + len(ruleFieldTypes) - 1) % len(ruleFieldTypes)
		}
	case "backspace":
		switch f.step {
		case 0:
			f.name = trimLastRune(f.name)
		case 1:
			if isNew {
				f.jsonRules = trimLastRune(f.jsonRules)
			}
		case valueStep:
			f.value = trimLastRune(f.value)
		}
		m.ppRuleForm = f
		return m, nil
	}

	switch f.step {
	case 0:
		if add := extractInputText(msg); add != "" {
			f.name += add
		}
	case 1:
		if isNew {
			if add := extractInputText(msg); add != "" {
				f.jsonRules += add
			}
		}
	case valueStep:
		if add := extractInputText(msg); add != "" {
			f.value += add
		}
	}
	m.ppRuleForm = f
	return m, nil
}

// ppCommitRuleForm — сохранение формы правила в профиль (аналог
// commitRuleForm глобального роутинга).
func (m model) ppCommitRuleForm() (tea.Model, tea.Cmd) {
	f := m.ppRuleForm
	pp := m.ppOpen
	if pp == nil {
		m.ppRuleForm = ppRuleFormState{}
		return m, nil
	}

	// В новом правиле заполнено поле JSON: правила импортируются пачкой.
	if f.editIdx < 0 && strings.TrimSpace(f.jsonRules) != "" {
		rules, err := parseExternalRulesJSON(f.jsonRules)
		if err != nil {
			// Форма остаётся открытой: можно поправить вставку и сохранить снова.
			m.noticeErr = apperr.New("parse", "json_invalid", err)
			return m, nil
		}
		pp.Rules = append(pp.Rules, rules...)
		m.ppSave()
		m.ppRuleForm = ppRuleFormState{}
		m.ppCursor = len(m.ppFlat()) - 1
		m.notice = fmt.Sprintf("Импортировано %d правил", len(rules))
		m.noticeErr = nil
		if m.ppRunning(pp.ID) {
			return m.beginConnectProxy(*pp, "Переподключение профиля…")
		}
		return m, nil
	}

	rawVals := strings.Split(f.value, ",")
	vals := make([]string, 0, len(rawVals))
	for _, v := range rawVals {
		if t := strings.TrimSpace(v); t != "" {
			vals = append(vals, t)
		}
	}
	if len(vals) == 0 {
		m.noticeErr = apperr.New("ui", "form_value", nil)
		return m, nil
	}

	name := strings.TrimSpace(f.name)
	if name == "" {
		name = vals[0]
	}

	isEdit := f.editIdx >= 0 && f.editIdx < len(pp.Rules)
	rule := config.RoutingRule{
		ID:       config.NewID(),
		Name:     name,
		Enabled:  true,
		Outbound: f.out,
	}
	if isEdit {
		rule.ID = pp.Rules[f.editIdx].ID
		rule.Enabled = pp.Rules[f.editIdx].Enabled
	}

	switch ruleFieldTypes[f.matchType].key {
	case "domain":
		rule.Domains = vals
	case "ip":
		rule.IPs = vals
	case "protocol":
		rule.Protocol = vals
	case "port":
		rule.Port = strings.Join(vals, ",")
	case "network":
		rule.Network = strings.Join(vals, ",")
	case "source":
		rule.Source = vals
	case "sourcePort":
		rule.SourcePort = strings.Join(vals, ",")
	case "localIP":
		rule.LocalIP = vals
	case "localPort":
		rule.LocalPort = strings.Join(vals, ",")
	case "inboundTag":
		rule.InboundTag = vals
	case "attrs":
		attrs := make(map[string]string, len(vals))
		for _, pair := range vals {
			k, v, ok := strings.Cut(pair, "=")
			if ok && strings.TrimSpace(k) != "" {
				attrs[strings.TrimSpace(k)] = strings.TrimSpace(v)
			}
		}
		if len(attrs) > 0 {
			rule.Attrs = attrs
		} else {
			m.noticeErr = apperr.New("ui", "form_value", nil)
			return m, nil
		}
	}

	if isEdit {
		pp.Rules[f.editIdx] = rule
	} else {
		pp.Rules = append(pp.Rules, rule)
	}
	m.ppSave()
	m.ppRuleForm = ppRuleFormState{}
	m.ppCursor = len(m.ppFlat()) - 1
	// Изменённые правила должны попасть в работающий конфиг сразу.
	if m.ppRunning(pp.ID) {
		return m.beginConnectProxy(*pp, "Переподключение профиля…")
	}
	return m, nil
}

// ppRuleFromExisting — предзаполнение формы правила профиля (аналог
// ruleFormFromExisting).
func (m model) ppRuleFromExisting(idx int, r config.RoutingRule) ppRuleFormState {
	f := ppRuleFormState{
		active:  true,
		editIdx: idx,
		name:    r.Name,
		out:     r.Outbound,
	}
	switch {
	case len(r.Domains) > 0:
		f.matchType = 0
		f.value = strings.Join(r.Domains, ", ")
	case len(r.IPs) > 0:
		f.matchType = 1
		f.value = strings.Join(r.IPs, ", ")
	case len(r.Protocol) > 0:
		f.matchType = 2
		f.value = strings.Join(r.Protocol, ", ")
	case r.Port != "":
		f.matchType = 3
		f.value = r.Port
	case r.Network != "":
		f.matchType = 4
		f.value = r.Network
	case len(r.Source) > 0:
		f.matchType = 5
		f.value = strings.Join(r.Source, ", ")
	case r.SourcePort != "":
		f.matchType = 6
		f.value = r.SourcePort
	case len(r.LocalIP) > 0:
		f.matchType = 7
		f.value = strings.Join(r.LocalIP, ", ")
	case r.LocalPort != "":
		f.matchType = 8
		f.value = r.LocalPort
	case len(r.InboundTag) > 0:
		f.matchType = 9
		f.value = strings.Join(r.InboundTag, ", ")
	case len(r.Attrs) > 0:
		f.matchType = 10
		keys := make([]string, 0, len(r.Attrs))
		for k := range r.Attrs {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		pairs := make([]string, 0, len(keys))
		for _, k := range keys {
			pairs = append(pairs, k+"="+r.Attrs[k])
		}
		f.value = strings.Join(pairs, ", ")
	}
	return f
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
		res, err := generator.BuildProfileConfig(&storeCopy, &pp)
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

// syncProxySubsCmd — обновление всех подписок профиля. UA — собственный
// User-Agent профиля; HWID — системный (профиль только решает, отправлять
// ли его).
func (m model) syncProxySubsCmd() tea.Cmd {
	pp := *m.ppOpen
	return func() tea.Msg {
		err := syncProxyProfileSubs(&pp, "")
		return proxySubsDone{err: err, pp: pp}
	}
}

// syncOneSubCmd — обновление одной подписки профиля (Enter или клик по её
// заголовку в списке серверов).
func (m model) syncOneSubCmd(gid string) tea.Cmd {
	pp := *m.ppOpen
	return func() tea.Msg {
		err := syncProxyProfileSubs(&pp, gid)
		return proxySubsDone{err: err, pp: pp}
	}
}

// syncProxyProfileSubs — обновить подписки профиля; onlyGID — только
// подписку с этим ID (пустая строка — все).
func syncProxyProfileSubs(pp *config.ProxyProfile, onlyGID string) error {
	var firstErr error
	for i := range pp.Subscriptions {
		sub := &pp.Subscriptions[i]
		if onlyGID != "" && sub.ID != onlyGID {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		res, err := parser.FetchSubscription(ctx, sub.URL, parser.FetchOptions{
			UserAgent:   pp.UserAgent,
			SendHWID:    pp.HWID != "",
			HWID:        pp.HWID,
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
				ID:       config.SubServerID(sub.ID, it.URI),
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
	// Серверы этой подписки, уже лежащие в профиле: узел с тем же URI —
	// тот же сервер, сохраняем его ID, чтобы выбор основного (кружок) и
	// правила ("sv:<id>") переживали обновление подписки.
	oldID := make(map[string]string)
	for _, s := range pp.Servers {
		if s.SubID != subID {
			continue
		}
		key := s.URI
		if key == "" {
			key = "raw:" + string(s.RawJSON)
		}
		oldID[key] = s.ID
	}
	kept := make([]config.Profile, 0, len(pp.Servers)+len(incoming))
	for _, s := range pp.Servers {
		if s.SubID != subID {
			kept = append(kept, s)
		}
	}
	for _, it := range incoming {
		key := it.URI
		if key == "" {
			key = "raw:" + string(it.RawJSON)
		}
		if id, ok := oldID[key]; ok {
			it.ID = id
		}
		kept = append(kept, it)
	}
	pp.Servers = kept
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

	// Окно скролла: список идёт парами (строка + пустая), окно вычисляется
	// чисто — та же формула используется в mouse-кликах.
	avail := maxInt(1, h/2)
	start := 0
	if m.ppListCursor >= avail {
		start = m.ppListCursor - avail + 1
	}
	if start > maxInt(0, len(m.pps)-avail) {
		start = maxInt(0, len(m.pps)-avail)
	}

	lines := make([]string, 0, h)
	end := start + avail
	if end > len(m.pps) {
		end = len(m.pps)
	}
	for pos := start; pos < end; pos++ {
		pp := m.pps[pos]
		selected := pos == m.ppListCursor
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

// ppOpenLayout — строки открытого профиля: фиксированная шапка (бокс
// параметров) и скроллящееся тело (сервера + правила). Каждая строка тела
// несёт индекс пункта сквозного списка (-1 — заголовок секции).
func (m model) ppOpenLayout(w, h int) (head []string, body []ppRLine, start, avail int) {
	flat := m.ppFlat()

	cur := m.ppCursor
	if cur < 0 || cur >= len(flat) {
		cur = 0
	}

	if m.ppSection == ppSecServers {
		return m.ppServersLayout(w, h, flat, cur)
	}
	if m.ppSection == ppSecRules {
		return m.ppRulesLayout(w, h, flat, cur)
	}
	return m.ppOverviewLayout(w, h, flat, cur)
}

// --- Обзор: боксы «Параметры», «Сервера», «Правила» ---

// ppGroupHeaderLine — заголовок группы как в глобальном списке серверов:
// стрелка сворачивания, имя, разделитель и счётчик справа.
func (m model) ppGroupHeaderLine(w int, gid, title string, info *config.SubInfo, count, flatIdx, cur int, arrow bool) string {
	ar := "    "
	if arrow {
		ar = " ▾  "
		if m.ppCollapsed[gid] {
			ar = " ▸  "
		}
	}
	arrow = false
	prefix := " "
	if cur >= 0 && flatIdx >= 0 && cur == flatIdx {
		prefix = styleAccent.Render("┃")
	}

	rightMeta := fmt.Sprintf("[%d]", count)
	if info != nil {
		rightMeta = fmt.Sprintf("%s · [%d]", formatSubCompact(info), count)
	}
	rightRendered := styleMuted.Render(" " + rightMeta + " ")

	leftFixed := termWidth(prefix) + termWidth(ar)
	rightW := termWidth(rightRendered)
	titleMax := maxInt(8, w-leftFixed-rightW-3)

	titleText := clipLine(uiutil.Display(title), titleMax)
	arrowStyle := styleAccent
	if cur >= 0 && flatIdx >= 0 && cur == flatIdx {
		titleText = styleCursorRow.Bold(true).Render(titleText)
		arrowStyle = styleAccent.Bold(true)
	} else {
		titleText = styleGroupRow.Bold(true).Render(titleText)
	}
	arrowRendered := arrowStyle.Render(ar)

	fillW := maxInt(1, w-leftFixed-termWidth(titleText)-rightW)
	var midFill string
	if fillW >= 4 {
		midFill = " " + styleMuted.Render(strings.Repeat("─", fillW-2)) + " "
	} else {
		midFill = strings.Repeat(" ", fillW)
	}

	headerLine := clipLine(prefix+arrowRendered+titleText+midFill+rightRendered, w)
	if cur >= 0 && flatIdx >= 0 && cur == flatIdx {
		headerLine = highlightRow(headerLine, w)
	}
	return headerLine
}

// ppServerLine — строка сервера как в глобальном списке: точка и тег
// протокола.
// ppPingItem — нода профиля для пинга: ключ результата "sv:<serverID>".
type ppPingItem struct {
	svID string
	prof config.Profile
}

// ppPingNodes — пинг нод профиля той же механикой, что глобальные серверы:
// те же pingState/formatPing/настройки (способ пинга — из глобальных
// настроек; режим tcping здесь не используется — обычный proxy_head-замер).
func (m model) ppPingNodes(items []ppPingItem) (tea.Model, tea.Cmd) {
	if len(items) == 0 {
		return m, nil
	}
	workers := 16
	if m.store.Settings.PingMode == config.PingModeICMP {
		workers = 32
	}
	sem := make(chan struct{}, workers)
	cmds := make([]tea.Cmd, 0, len(items))
	for _, it := range items {
		m.pings[it.svID] = pingState{loading: true}
		cmds = append(cmds, m.ppPingNodeCmd(it.svID, it.prof, sem))
	}
	m.notice = fmt.Sprintf("Пингую %d серверов (%s)...", len(items), pingModeLabel(m.store.Settings.PingMode))
	m.noticeErr = nil
	return m, tea.Batch(cmds...)
}

// ppPingNodeCmd — тот же pingProfileCmd, но ключ результата "sv:<id>",
// чтобы пинг видели и вкладка «Сервера», и модалка аутбаунда.
func (m model) ppPingNodeCmd(svID string, prof config.Profile, sem chan struct{}) tea.Cmd {
	inner := m.pingProfileCmd(prof, sem)
	return func() tea.Msg {
		msg := inner()
		if pm, ok := msg.(pingResultMsg); ok {
			pm.profileID = svID
			return pm
		}
		return msg
	}
}

// ppPingPickerCmd — пинг всех серверов модалки аутбаунда.
func (m model) ppPingPickerCmd() (tea.Model, tea.Cmd) {
	if m.ppOpen == nil || !m.ppOutPicker.active {
		return m, nil
	}
	rows := m.ppPickerRows()
	items := make([]ppPingItem, 0, len(rows))
	for _, r := range rows {
		if r.isHeader {
			continue
		}
		id := strings.TrimPrefix(r.out, "sv:")
		for i := range m.ppOpen.Servers {
			if m.ppOpen.Servers[i].ID == id {
				items = append(items, ppPingItem{svID: r.out, prof: m.ppOpen.Servers[i]})
				break
			}
		}
	}
	return m.ppPingNodes(items)
}

func (m model) ppServerLine(w, idx, flatIdx, cur int) string {
	pp := m.ppOpen
	srv := pp.Servers[idx]
	prefix := "   "
	if cur >= 0 && flatIdx >= 0 && cur == flatIdx {
		prefix = " " + styleAccent.Render("▸ ")
	}

	dot := m.ppServerMark(idx)
	protoTag := styleMuted.Render(fmt.Sprintf("[%-5s] ", shortProto(srv.Protocol)))

	right := ""
	if ps, ok := m.pings["sv:"+srv.ID]; ok {
		right = " " + formatPing(ps)
	}

	leftFixed := termWidth(prefix) + termWidth(dot) + termWidth(protoTag)
	rightW := termWidth(right)
	nameMax := maxInt(8, w-leftFixed-rightW-1)

	nameText := clipLine(uiutil.Display(srv.Name), nameMax)
	if cur >= 0 && flatIdx >= 0 && cur == flatIdx {
		nameText = styleCursorRow.Render(nameText)
	}

	pad := maxInt(0, w-leftFixed-termWidth(nameText)-rightW)
	serverLine := clipLine(prefix+dot+protoTag+nameText+strings.Repeat(" ", pad)+right, w)
	if cur >= 0 && flatIdx >= 0 && cur == flatIdx {
		serverLine = highlightRow(serverLine, w)
	}
	return serverLine
}

// ppRuleLine — строка правила в точности как в глобальном профиле роутинга.
func (m model) ppRuleLine(w, flatIdx, cur int, r config.RoutingRule) string {
	prefix := "  "
	if cur >= 0 && flatIdx >= 0 && cur == flatIdx {
		prefix = styleAccent.Render("▸ ")
	}
	chk := styleMuted.Render("[ ] ")
	if r.Enabled {
		chk = styleGreen.Render("[x] ")
	}
	badge := ppBadge(r.Outbound, m.ppOpen)
	summary := summarizeRule(r)

	leftW := termWidth(prefix) + termWidth(chk) + termWidth(badge) + 1
	maxText := maxInt(8, w-leftW-1)

	ruleName := uiutil.Display(r.Name)
	label := ruleName
	if summary != "" {
		label = ruleName + " " + styleMuted.Render("("+summary+")")
	}
	if cur >= 0 && flatIdx >= 0 && cur == flatIdx {
		label = styleCursorRow.Render(clipLine(ruleName+" ("+summary+")", maxText))
	} else {
		label = clipLine(label, maxText)
	}
	row := clipLine(prefix+chk+badge+" "+label, w)
	if cur >= 0 && flatIdx >= 0 && cur == flatIdx {
		row = highlightRow(row, w)
	}
	return row
}

// ppSelectedBoxRow — выделенный заголовок бокса выглядит как выделенная
// строка «Параметров»: акцентный «▸», текст курсорным стилем, заливка по
// внутренности бокса; рамки по краям остаются в цвете рамки.
func ppSelectedBoxRow(ln string, innerW int, title string) string {
	runes := []rune(ln)
	var ends []int // rune-индексы рамок '│' (вне escape-последовательностей)
	inEsc := false
	for i, c := range runes {
		switch {
		case c == 0x1b:
			inEsc = true
		case inEsc:
			if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
				inEsc = false
			}
		case c == 0x2502 && !inEsc:
			ends = append(ends, i)
		}
	}
	if len(ends) != 2 {
		return ln // структура не распознана — не рискуем
	}
	l, r := ends[0], ends[1]
	// Код правой рамки: последний escape перед правой рамкой.
	lastEsc := r
	for j := r - 1; j > l; j-- {
		if runes[j] == 0x1b {
			lastEsc = j
			break
		}
	}
	bAt := func(ri int) int { return len(string(runes[:ri])) }
	innerStart := bAt(l) + 3 // '│' — 3 байта
	innerEnd := bAt(lastEsc)
	inner := styleAccent.Render("▸ ") + styleAccent.Bold(true).Render(clipLine(title, innerW-2))
	return ln[:innerStart] + highlightRow(inner, innerW) + ln[innerEnd:]
}

// ppRulePreviewLine — серая строка правила в превью обзора: из меню
// профиля правила не редактируются, полный редактор — в секции «Правила».
func (m model) ppRulePreviewLine(w int, r config.RoutingRule) string {
	chk := "[ ] "
	if r.Enabled {
		chk = "[x] "
	}
	label := uiutil.Display(r.Name) + " · " + m.ppOutboundLabel(r.Outbound)
	return styleMuted.Render(clipLine("   "+chk+label, w))
}

// ppScrollWindow — окно прокрутки: ppScroll, зажатый в границы тела.
// Подгонку к курсору делает ppSyncScroll при движении курсора.
func ppScrollWindow(bodyLen, avail, scroll int) int {
	maxStart := maxInt(0, bodyLen-avail)
	return clampInt(scroll, 0, maxStart)
}

// --- Обзор: боксы «Параметры», «Сервера», «Правила» ---

func (m model) ppOverviewLayout(w, h int, flat []ppLine, cur int) (head []string, body []ppRLine, start, avail int) {
	pp := m.ppOpen
	innerW := maxInt(20, w-4)

	// Бокс «Параметры профиля»: Название / User-Agent / HWID.
	const blurred = "⠿⠿⠿⠿⠿⠿⠿⠿"
	uaVal := ""
	if strings.TrimSpace(pp.UserAgent) != "" {
		uaVal = blurred
	}
	hwid := strings.TrimSpace(pp.HWID)
	if hwid != "" {
		hwid = blurred
	} else {
		hwid = onOffLabel(false)
	}
	paramRows := []string{
		renderSettingRow("Название", uiutil.Display(pp.Name), cur == 0, innerW),
		renderSettingRow("User-Agent", uaVal, cur == 1, innerW),
		renderSettingRow("HWID", hwid, cur == 2, innerW),
	}
	head = strings.Split(renderBox("Параметры профиля", paramRows, w), "\n")

	// Боксы «Сервера (N)» и «Правила (N)»: кликабельный заголовок — вход
	// в секцию; список под ним — только заголовки подписок (серверы) /
	// серые строки (правила — редактируются только в секции).
	pushBox := func(title string, sec int, preview func(entryIdx int) []ppPrevRow) {
		entryIdx := -1
		for i, ln := range flat {
			if ln.kind == ppPtSec && ln.sub == sec {
				entryIdx = i
				break
			}
		}
		var rows []ppPrevRow
		if sec != ppSecServers || !m.ppPrevColl[sec] {
			rows = preview(entryIdx)
		}
		lines := strings.Split(renderBox(title, ppPrevRowLines(rows), w), "\n")
		for i, ln := range lines {
			pt := -1
			if i == 1 {
				pt = entryIdx // строка-вход: сам заголовок бокса
				if cur == entryIdx {
					ln = ppSelectedBoxRow(ln, innerW, title)
				}
			} else if i >= 2 && i-2 < len(rows) {
				pt = rows[i-2].point // строки превью — свои пункты
			}
			body = append(body, ppRLine{line: clipLine(ln, w), point: pt, sec: sec})
		}
	}

	// Стрелка в заголовке бокса: ▾ — превью развёрнуто, ▸ — свёрнуто.
	// Бокс «Сервера» несворачиваем — стрелки у него нет.
	arrowOf := func(sec int) string {
		if sec == ppSecServers {
			return ""
		}
		if m.ppPrevColl[sec] {
			return " ▸"
		}
		return " ▾"
	}

	pushBox(fmt.Sprintf("Сервера (%d)%s", len(pp.Servers), arrowOf(ppSecServers)), ppSecServers, func(entryIdx int) []ppPrevRow {
		subs := m.ppPreviewGroups()
		if len(subs) == 0 {
			return []ppPrevRow{{line: styleMuted.Render("   Серверов нет.")}}
		}
		// В превью — только имена подписок; каждое имя выделяется и по
		// клику/Enter обновляет подписку. Серверы — в секции.
		out := make([]ppPrevRow, 0, len(subs))
		for i, g := range subs {
			out = append(out, ppPrevRow{
				line:  m.ppGroupHeaderLine(w, g.gid, g.title, g.info, len(g.indices), entryIdx+1+i, cur, false),
				point: entryIdx + 1 + i,
			})
		}
		return out
	})

	pushBox(fmt.Sprintf("Правила (%d)%s", len(pp.Rules), arrowOf(ppSecRules)), ppSecRules, func(int) []ppPrevRow {
		if len(pp.Rules) == 0 {
			return []ppPrevRow{{line: styleMuted.Render("   Правил нет.")}}
		}
		// Серые строки: из меню профиля правила не редактируются.
		var out []ppPrevRow
		for _, r := range pp.Rules {
			out = append(out, ppPrevRow{line: m.ppRulePreviewLine(w, r)})
		}
		return out
	})

	avail = maxInt(2, h-len(head))
	start = ppScrollWindow(len(body), avail, m.ppScroll)
	return head, body, start, avail
}

// --- Секция «Сервера»: полный список с управлением ---

func (m model) ppServersLayout(w, h int, flat []ppLine, cur int) (head []string, body []ppRLine, start, avail int) {
	pp := m.ppOpen
	body = append(body, ppRLine{
		line:  clipLine(styleMuted.Render(fmt.Sprintf("Сервера (%d):", len(pp.Servers))), w),
		point: -1, sec: ppSecServers,
	})
	if len(pp.Servers) == 0 {
		body = append(body, ppRLine{line: styleMuted.Render("  Серверов нет."), point: -1, sec: ppSecServers})
	}
	for gi, ln := range flat {
		switch ln.kind {
		case ppPtGroupHdr:
			body = append(body, ppRLine{
				line:  m.ppGroupHeaderLine(w, ln.gid, ln.title, ln.info, ln.sub, gi, cur, true),
				point: gi, sec: ppSecServers,
			})
		case ppPtServer:
			body = append(body, ppRLine{line: m.ppServerLine(w, ln.sub, gi, cur), point: gi, sec: ppSecServers})
		}
	}

	avail = maxInt(2, h)
	start = ppScrollWindow(len(body), avail, m.ppScroll)
	return nil, body, start, avail
}

// --- Секция «Правила»: полный список с управлением ---

func (m model) ppRulesLayout(w, h int, flat []ppLine, cur int) (head []string, body []ppRLine, start, avail int) {
	pp := m.ppOpen
	body = append(body, ppRLine{
		line:  clipLine(styleMuted.Render(fmt.Sprintf("Правила (%d) · Shift+↑↓ перетащить:", len(pp.Rules))), w),
		point: -1, sec: ppSecRules,
	})
	if len(pp.Rules) == 0 {
		body = append(body, ppRLine{line: styleMuted.Render("  Правил нет."), point: -1, sec: ppSecRules})
	}
	for i, ln := range flat {
		if ln.kind != ppPtRule {
			continue
		}
		body = append(body, ppRLine{line: m.ppRuleLine(w, i, cur, pp.Rules[ln.sub]), point: i, sec: ppSecRules})
	}

	avail = maxInt(2, h)
	start = ppScrollWindow(len(body), avail, m.ppScroll)
	return nil, body, start, avail
}

func (m model) renderPPOpen(w, h int) string {
	head, body, start, avail := m.ppOpenLayout(w, h)

	end := start + avail
	if end > len(body) {
		end = len(body)
	}
	lines := make([]string, 0, h)
	lines = append(lines, head...)
	if len(lines) > h {
		lines = lines[:h]
	}
	for _, l := range body[start:end] {
		lines = append(lines, l.line)
	}
	return padLines(lines, h)
}

// --- Формы (стиль окна добавления подписки) ---

// renderBoxForm — окно формы: рамка с заголовком внутри, поля, короткая
// подсказка внизу.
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

func (m model) renderPPForm(w, h int) string {
	innerW := maxInt(20, w-4)
	bar := styleAccent.Render("█")
	f := m.ppForm

	nameVal := fieldValue(f.name, f.namePasted)
	uaVal := fieldValue(f.ua, f.uaPasted)
	hwidVal := fieldValue(f.hwid, f.hwidPasted)
	if f.step == 0 {
		nameVal += bar
	}
	if f.step == 1 {
		uaVal += bar
	}
	if f.step == 2 {
		hwidVal += bar
	}

	var rows []string
	rows = append(rows, wrapField("1. Название", nameVal, f.step == 0, innerW)...)
	rows = append(rows, wrapField("2. User-Agent", uaVal, f.step == 1, innerW)...)
	rows = append(rows, wrapField("3. HWID", hwidVal, f.step == 2, innerW)...)
	title := "Новый профиль прокси"
	if f.editID != "" {
		title = "Настройки профиля"
	}
	return renderBoxForm(w, h, title, rows, "  ↑↓ поля · Enter — далее / сохранить · Esc")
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
	if strings.TrimSpace(m.ppOpen.HWID) != "" {
		hwid = m.ppOpen.HWID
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

// renderOutPicker — модалка выбора аутбаунда правила: direct / block /
// серверы профиля по группам. Позиционная сетка для мыши считается так же,
// как в renderBoxForm: верх рамки, заголовок, строки, низ.
func (m model) renderOutPicker(w, h int) string {
	rows := m.ppPickerRows()
	cur := m.ppPickerOut()
	maxVis := m.ppPickerMaxVisible(h)

	scroll := clampInt(m.ppOutPicker.scroll, 0, maxInt(0, len(rows)-maxVis))
	end := scroll + maxVis
	if end > len(rows) {
		end = len(rows)
	}
	innerW := maxInt(20, w-4)
	lines := make([]string, 0, end-scroll+1)
	for i := scroll; i < end; i++ {
		r := rows[i]
		if r.isHeader {
			// Hover мышью или курсор на заголовке — выделение с полоской,
			// как у курсорных строк всех списков.
			f, c := -1, -1
			if i == m.ppOutPicker.hover || i == m.ppOutPicker.cursor {
				f, c = 0, 0
			}
			// Цветной заголовок группы — как в списках по всему приложению.
			lines = append(lines, clipLine(m.ppGroupHeaderLine(innerW, r.gid, r.title, r.info, r.count, f, c, true), innerW))
			continue
		}
		sel := i == m.ppOutPicker.cursor
		prefix := "  "
		if sel {
			prefix = styleAccent.Render("▸ ")
		}
		val := r.label
		if r.out == cur {
			val += " " + styleGreen.Render("✓")
		}
		if ps, ok := m.pings[r.out]; ok {
			val += " " + formatPing(ps)
		}
		// Рабочие ноды: сервер задействован во включённых правилах, пока
		// профиль запущен — заполненный кружок, как в глобальном списке.
		if strings.HasPrefix(r.out, "sv:") && m.ppRunning(m.ppOpen.ID) &&
			m.ppServerInRules(m.ppOpen, strings.TrimPrefix(r.out, "sv:")) {
			val = styleAccent.Render("● ") + val
		}
		if sel {
			val = styleCursorRow.Render(val)
		}
		line := clipLine(prefix+val, innerW)
		if sel {
			line = highlightRow(line, innerW)
		}
		lines = append(lines, line)
	}
	return renderBoxForm(w, h, "Аутбаунд правила", lines, "  ↑↓ · Enter — выбрать · P — пинг · Esc")
}

// renderPPRuleForm — копия глобальной renderRuleForm, адаптированная под
// профиль: действие циклит и собственные серверы профиля.
func (m model) renderPPRuleForm(w, h int) string {
	innerW := maxInt(20, w-4)
	bar := styleAccent.Render("█")
	f := m.ppRuleForm
	isNew := f.editIdx < 0
	typeStep, valueStep, outStep, _ := f.steps()

	nameVal := f.name
	if f.step == 0 {
		nameVal += bar
	}
	valText := f.value
	if f.step == valueStep {
		valText += bar
	}
	isOutStep := f.step == outStep

	typeNum, valNum, outNum := 2, 3, 4
	ft := ruleFieldTypes[f.matchType]
	var rows []string
	rows = append(rows, wrapField("1. Название", nameVal, f.step == 0, innerW)...)
	if isNew {
		typeNum, valNum, outNum = 3, 4, 5
		jVal := fieldValue(f.jsonRules, f.jsonPasted)
		if r := []rune(jVal); len(r) > 120 {
			jVal = fmt.Sprintf("[%d симв.] %s ... %s", len(r), string(r[:45]), string(r[len(r)-45:]))
		}
		if f.step == 1 {
			jVal += bar
		}
		rows = append(rows, wrapField("2. JSON правил (опц.)", jVal, f.step == 1, innerW)...)
		rows = append(rows, clipLine(styleMuted.Render("   Вставь [{...}] или путь к .json — добавятся все правила пачкой"), innerW))
	}
	rows = append(rows, renderFormField(fmt.Sprintf("%d. Тип (←/→)", typeNum), "["+ft.label+"]", f.step == typeStep, innerW))
	rows = append(rows, wrapField(fmt.Sprintf("%d. Значения", valNum), valText, f.step == valueStep, innerW)...)
	rows = append(rows, clipLine(styleMuted.Render("   пр.: "+ft.hint), innerW))
	rows = append(rows, renderFormField(fmt.Sprintf("%d. Действие", outNum),
		"[Аутбаунд: "+m.ppOutboundLabel(f.out)+"]", isOutStep, innerW))
	rows = append(rows, clipLine(styleMuted.Render("   Enter — выбрать аутбаунд (direct, block, серверы, подписки)"), innerW))

	title := "Новое правило профиля"
	if !isNew {
		title = "Редактирование правила профиля"
	}
	return renderBoxForm(w, h, title, rows, "  ↑↓ поля · Enter далее · Ctrl+S сохр · Esc")
}
