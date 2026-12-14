package tray

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"fyne.io/systray"

	"xray-tui/internal/applog"
	"xray-tui/internal/autostart"
	"xray-tui/internal/config"
	"xray-tui/internal/daemon"
	"xray-tui/internal/generator"
	"xray-tui/internal/ipc"
	"xray-tui/internal/osutil"
	"xray-tui/internal/uiutil"
)

const trayLockName = "fluffify-tray"

// EnsureRunning запускает иконку трея в отвязанной фоновой сессии, если она ещё не запущена.
func EnsureRunning() {
	if unlock, ok := osutil.TryLock(trayLockName); !ok {
		return // трей уже работает
	} else {
		unlock()
	}

	exe, err := osutil.MainExe()
	if err != nil {
		return
	}
	cmd := exec.Command(exe, "tray")
	osutil.Detach(cmd)
	_ = cmd.Start()
}

func Run(socketPath string) {
	osutil.HideConsole()
	applog.Init("tray")
	applog.Event("tray started", "socket", socketPath)

	// Тёмное/системное меню — до создания пунктов (Windows; на Linux no-op).
	applyMenuTheme()

	unlock, ok := osutil.TryLock(trayLockName)
	if !ok {
		return
	}
	defer unlock()

	// Панель задач должна существовать до постановки иконки: при автозапуске
	// из реестра трей стартует раньше explorer.exe, и без ожидания иконка
	// не появляется (трей «не запускается»). На живой системе — мгновенно.
	waitForTaskbar()

	ensureDaemon(socketPath)

	systray.Run(func() {
		onReady(socketPath)
	}, func() {})
}

func ensureDaemon(socketPath string) {
	client := ipc.NewClient(socketPath)
	if _, err := client.Status(); err == nil {
		return
	}
	if autostart.Start() && waitForDaemon(client, 1500*time.Millisecond) {
		return
	}

	if runtime.GOOS == "windows" {
		// В Windows демон обязан работать с правами администратора (TUN),
		// поэтому при старте трея (включая автозапуск «В трее») поднимаем
		// его всегда и с запросом UAC: сам демон стартует без окон консоли
		// (daemon-hidden). Если UAC отклонён — фоллбэк на обычный демон:
		// прокси будет работать, а TUN при подключении сам перезапросит права.
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		err := daemon.StartElevated(ctx, socketPath)
		cancel()
		if err == nil {
			return
		}
		startDaemonDetached()
		waitForDaemon(client, 3*time.Second)
		return
	}

	startDaemonDetached()
	waitForDaemon(client, 1500*time.Millisecond)
}

// startDaemonDetached поднимает демон в отвязанной фоновой сессии.
func startDaemonDetached() {
	exe, err := osutil.MainExe()
	if err != nil {
		return
	}
	cmd := exec.Command(exe, "daemon")
	osutil.Detach(cmd)
	_ = cmd.Start()
}

func waitForDaemon(client *ipc.Client, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := client.Status(); err == nil {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false
}

// serverTitle — имя сервера в меню: человеческое имя или адрес.
func serverTitle(p config.Profile) string {
	title := uiutil.Display(p.Name)
	if strings.TrimSpace(title) == "" {
		title = p.Address
	}
	return title
}

func onReady(socketPath string) {
	// Повторно применяем тёмную тему меню: окно systray уже создано,
	// пункты меню — ещё нет (Windows; на Linux no-op).
	applyMenuTheme()

	client := ipc.NewClient(socketPath)

	accentPath := trayAccentPath()
	lastAccentMod := fileModTime(accentPath)
	accentHex := trayIconColor()
	themeNow := trayTheme()
	iconOff, iconOn, iconErr := buildTrayIcons(accentHex)

	systray.SetIcon(iconOff)
	systray.SetTitle("Fluffify")
	systray.SetTooltip("Fluffify — отключено")

	mStatus := systray.AddMenuItem("Отключено", "Текущий статус")
	mStatus.Disable()

	systray.AddSeparator()
	mConnect := systray.AddMenuItem("Подключить", "Подключить активный сервер")
	mStop := systray.AddMenuItem("Остановить", "Остановить VPN (ядро Xray)")
	mReconnect := systray.AddMenuItem("Переподключить", "Перезапустить Xray с текущим конфигом")

	mServers := systray.AddMenuItem("Серверы", "Выбрать и подключить ноду")
	// Серверы — живое дерево «подписка → её серверы» (плюс группа своих
	// ключей). fyne/systray v1.12 умеет Remove, поэтому список не ограничен
	// пулом слотов: при изменении подписок/серверов подменю пересобирается,
	// а в остальное время обновляется только галочка активного сервера.
	//
	// Листание длинных списков — каскадом через «▼»: Qt закрывает меню после
	// клика по любому обычному пункту, поэтому «▼» сделан родительским
	// пунктом С ПОДМЕНЮ — клик/наведение открывает следующую страницу, а
	// само меню остаётся открытым (многоразовая листалка, страницы идут
	// каскадом вправо). Страницы строятся сразу до последней; там «▼» нет —
	// кликать нечего и меню не схлопывается. На Windows системное меню
	// скроллится колёсиком само — отдаём полный список.
	selectProfCh := make(chan string, 4)
	type serverItem struct {
		item      *systray.MenuItem
		profID    string // "" — пункт-группа или листалка, клики не обрабатываются
		name      string // отображаемое имя сервера (без кружка; для поиска активного)
		baseTitle string // заголовок пункта без кружка
		mark      string // текущий кружок перед именем (""/"● "/"○ ")
	}
	var (
		serverItems []serverItem
		serverSig   string
	)
	// serversPage — максимум серверов на страницу (влезает на любой экран).
	const serversPage = 20
	mNoServers := mServers.AddSubMenuItem("Нет серверов — добавь в Fluffify", "")
	mNoServers.Disable()

	// serversSig — структурная подпись списка: имена подписок и серверов.
	// Пересобираем меню только когда она меняется — иначе трей на Windows
	// перерисовывал бы пункты на каждый тик и лагал.
	serversSig := func(store *config.Store) string {
		var b strings.Builder
		for _, sub := range store.Subscriptions {
			fmt.Fprintf(&b, "s:%s:%s;", sub.ID, uiutil.Display(sub.Name))
		}
		for _, p := range store.Profiles {
			fmt.Fprintf(&b, "p:%s:%s:%s;", p.SubID, p.ID, serverTitle(p))
		}
		return b.String()
	}

	rebuildServers := func(store *config.Store) {
		for _, si := range serverItems {
			si.item.Remove()
		}
		serverItems = nil

		// addGroup строит каскад страниц: страница 0 — в подменю группы, далее
		// каждая страница — дети «▼» предыдущей (по serversPage серверов;
		// на Windows — всё сразу).
		addGroup := func(key, groupTitle string, profiles []config.Profile) {
			if len(profiles) == 0 {
				return
			}
			_ = key
			parent := mServers.AddSubMenuItem(
				fmt.Sprintf("%s (%d)", groupTitle, len(profiles)), "")
			serverItems = append(serverItems, serverItem{item: parent})

			host := parent
			from := 0
			for {
				end := len(profiles)
				if runtime.GOOS != "windows" && end-from > serversPage {
					end = from + serversPage
				}
				for _, p := range profiles[from:end] {
					title := serverTitle(p)
					item := host.AddSubMenuItem(title, "")
					serverItems = append(serverItems, serverItem{item: item, profID: p.ID, name: title, baseTitle: title})
					go func(id string, ch <-chan struct{}) {
						for range ch {
							selectProfCh <- id
						}
					}(p.ID, item.ClickedCh)
				}
				if end >= len(profiles) {
					break
				}
				// «▼» — родительский пункт с подменю: клик/наведение открывает
				// следующую страницу, меню НЕ закрывается.
				down := host.AddSubMenuItem("▼",
					fmt.Sprintf("листать вниз (ещё %d)", len(profiles)-end))
				serverItems = append(serverItems, serverItem{item: down})
				host = down
				from = end
			}
		}

		var locals []config.Profile
		for _, p := range store.Profiles {
			if p.SubID == "" {
				locals = append(locals, p)
			}
		}
		addGroup("locals", "Свои серверы", locals)
		for _, sub := range store.Subscriptions {
			var ps []config.Profile
			for _, p := range store.Profiles {
				if p.SubID == sub.ID {
					ps = append(ps, p)
				}
			}
			addGroup("sub:"+sub.ID, uiutil.Display(sub.Name), ps)
		}

		if len(serverItems) == 0 {
			mNoServers.Show()
		} else {
			mNoServers.Hide()
		}
	}

	// Подменю изолированных профилей прокси — после «Серверы», перед
	// «Профили правил». Ведёт себя как выбор сервера: клик по выключенному
	// профилю включает его, клик по включённому — выключает.
	mPP := systray.AddMenuItem("Профили прокси", "Включить/выключить изолированный профиль")
	selectPPCh := make(chan string, 4)
	type ppItem struct {
		item    *systray.MenuItem
		ppID    string // "" — заголовок группы, клики не обрабатываются
		checked bool   // текущее состояние чекбокса (чтобы не мигать тикам)
	}
	var (
		ppItems []ppItem
		ppSig   string
	)
	mNoPP := mPP.AddSubMenuItem("Нет профилей — создай в Fluffify", "")
	mNoPP.Disable()

	ppListSig := func(pps []config.ProxyProfile) string {
		var b strings.Builder
		for _, pp := range pps {
			fmt.Fprintf(&b, "pp:%s:%s;", pp.ID, uiutil.Display(pp.Name))
		}
		return b.String()
	}

	rebuildPPs := func(pps []config.ProxyProfile) {
		for _, it := range ppItems {
			it.item.Remove()
		}
		ppItems = nil
		for _, pp := range pps {
			item := mPP.AddSubMenuItemCheckbox(uiutil.Display(pp.Name), "", false)
			ppItems = append(ppItems, ppItem{item: item, ppID: pp.ID})
			go func(id string, ch <-chan struct{}) {
				for range ch {
					selectPPCh <- id
				}
			}(pp.ID, item.ClickedCh)
		}
		if len(ppItems) == 0 {
			mNoPP.Show()
		} else {
			mNoPP.Hide()
		}
	}

	// Подменю выбора профиля правил роутинга
	mRouting := systray.AddMenuItem("Профили правил", "Выбрать профиль правил роутинга")
	selectRoutingCh := make(chan string, 4) // "" = выключить роутинг
	mRoutingOff := mRouting.AddSubMenuItemCheckbox("Выкл (без правил)", "", false)
	routingOffChecked := false
	go func() {
		for range mRoutingOff.ClickedCh {
			selectRoutingCh <- ""
		}
	}()

	// Профили роутинга — динамическое подменю, как серверы: пул скрытых
	// слотов на Windows рисовал пустые строки с прочерком, а fyne/systray
	// v1.12 умеет Remove.
	selectRoutingProfCh := make(chan string, 4)
	type routingItem struct {
		item *systray.MenuItem
		id   string
	}
	var (
		routingItems   []routingItem
		routingListSig string
		checkedRouting string
	)
	routingSig := func(store *config.Store) string {
		var b strings.Builder
		for i := range store.Routing.Profiles {
			rp := store.Routing.Profiles[i]
			name := uiutil.Display(rp.Name)
			if strings.TrimSpace(name) == "" {
				name = rp.ID
			}
			fmt.Fprintf(&b, "%s:%s;", rp.ID, name)
		}
		return b.String()
	}
	rebuildRouting := func(store *config.Store) {
		for _, ri := range routingItems {
			ri.item.Remove()
		}
		routingItems = nil
		for i := range store.Routing.Profiles {
			rp := store.Routing.Profiles[i]
			title := uiutil.Display(rp.Name)
			if strings.TrimSpace(title) == "" {
				title = rp.ID
			}
			item := mRouting.AddSubMenuItemCheckbox(
				title, fmt.Sprintf("%d правил", len(rp.Rules)), false)
			routingItems = append(routingItems, routingItem{item: item, id: rp.ID})
			go func(id string, ch <-chan struct{}) {
				for range ch {
					selectRoutingProfCh <- id
				}
			}(rp.ID, item.ClickedCh)
		}
		checkedRouting = ""
	}

	systray.AddSeparator()
	// Отладка: выбор режима TUN/Proxy и перезапуск демона с правами.
	mDebug := systray.AddMenuItem("Отладка", "Режим TUN/Proxy и демон с правами администратора")
	mModeTUN := mDebug.AddSubMenuItemCheckbox("TUN", "Системный TUN", false)
	mModeProxy := mDebug.AddSubMenuItemCheckbox("Proxy", "Локальный SOCKS/HTTP", false)
	mDebug.AddSeparator()
	// Перезапуск демона с правами администратора: в Windows без этого TUN
	// не поднять (виртуальный адаптер создаёт только админ).
	mElevate := mDebug.AddSubMenuItem("Демон от администратора",
		"Перезапустить демон с правами администратора — нужно для TUN (запрос UAC)")
	elevateCh := make(chan error, 1)

	systray.AddSeparator()
	mOpen := systray.AddMenuItem("Открыть Fluffify", "Открыть интерфейс Fluffify")
	mQuit := systray.AddMenuItem("Выйти", "Остановить все процессы Fluffify и Xray и закрыть трей")

	// Кэш состояния — шлём обновления в DBus только при реальных изменениях
	lastIconState := "off"
	lastTooltip := "Fluffify — отключено"
	lastStatusTitle := "Отключено"
	modeTUNChecked := false
	modeProxyChecked := false

	setCheckbox := func(item *systray.MenuItem, cur *bool, want bool) {
		if *cur == want {
			return
		}
		*cur = want
		if want {
			item.Check()
		} else {
			item.Uncheck()
		}
	}

	// actionErr — последняя ошибка действия (подключение, TUN): показываем её,
	// пока операция не завершится успешно.
	actionErr := ""
	// pendingPP — изолированный профиль, выбранный до починки демона.
	var pendingPP *config.ProxyProfile

	// pendingConnect — сервер, выбранный до починки демона: подключаем его
	// сразу после самоподнятия демона с правами.
	var pendingConnect *config.Profile

	syncUI := func() {
		// Живое обновление цвета при смене акцента (KDE Plasma; на Windows путь пуст)
		if accentPath != "" {
			if mod := fileModTime(accentPath); !mod.Equal(lastAccentMod) {
				lastAccentMod = mod
				if curAccent := trayIconColor(); curAccent != accentHex {
					accentHex = curAccent
					iconOff, iconOn, iconErr = buildTrayIcons(accentHex)
					lastIconState = ""
				}
			}
		}

		// На Windows переключение светлой/тёмной темы меняет нейтральную иконку.
		if cur := trayTheme(); cur != themeNow {
			themeNow = cur
			iconOff, iconOn, iconErr = buildTrayIcons(accentHex)
			lastIconState = ""
		}

		st, err := client.Status()
		store, _ := config.Load()

		activeID := ""
		if store != nil {
			activeID = store.Settings.ActiveProfileID
			setCheckbox(mModeTUN, &modeTUNChecked, store.Settings.Mode == config.ModeTUN)
			setCheckbox(mModeProxy, &modeProxyChecked, store.Settings.Mode != config.ModeTUN)

			// Роутинг: пересборка только при изменении списка профилей,
			// иначе — только галочка активного профиля.
			if sig := routingSig(store); sig != routingListSig {
				routingListSig = sig
				rebuildRouting(store)
			}
			wantRouting := ""
			if store.Routing.Enabled {
				wantRouting = store.Routing.ActiveProfileID
			}
			if wantRouting != checkedRouting {
				for _, ri := range routingItems {
					switch ri.id {
					case checkedRouting:
						ri.item.Uncheck()
					case wantRouting:
						ri.item.Check()
					}
				}
				checkedRouting = wantRouting
			}
			setCheckbox(mRoutingOff, &routingOffChecked, !store.Routing.Enabled)
			// Серверы: пересобираем дерево только при изменении списка
			// (добавили ноду или подписку в TUI); в остальных тиках — только
			// галочка активного сервера, без перерисовки всего меню.
			if sig := serversSig(store); sig != serverSig {
				serverSig = sig
				rebuildServers(store)
			}
			// Кружки перед серверами: подключённая нода — заполненная ●,
			// последняя (ActiveProfileID, пока не подключено) — контурная ○.
			// Цвет пункта в меню Windows задать нельзя (Win32-меню моноцветно),
			// поэтому — только символы; заголовки меняем только при смене метки.
			running := st != nil && st.Running
			runningProf := ""
			if running {
				for i := range serverItems {
					si := &serverItems[i]
					if si.profID == "" {
						continue
					}
					// Активный сервер сравниваем по ID; по имени — только если
					// демон не прислал ID (имена нод могут повторяться).
					if (st.ProfileID != "" && si.profID == st.ProfileID) ||
						(st.ProfileID == "" && si.name == st.Profile) {
						runningProf = si.profID
						break
					}
				}
			}
			for i := range serverItems {
				si := &serverItems[i]
				if si.profID == "" {
					continue
				}
				var mark string
				switch {
				case running && si.profID == runningProf:
					mark = "● "
				case !running && activeID != "" && si.profID == activeID:
					mark = "○ "
				}
				if mark != si.mark {
					si.item.SetTitle(mark + si.baseTitle)
					si.mark = mark
				}
			}
			// Изолированные профили: пересборка только при изменении списка,
			// иначе — только метка включённого профиля (●).
			if pps, ppErr := config.LoadProxyProfiles(); ppErr == nil {
				if sig := ppListSig(pps); sig != ppSig {
					ppSig = sig
					rebuildPPs(pps)
				}
				ppRunningID := ""
				if running && strings.HasPrefix(st.ProfileID, "pp:") {
					ppRunningID = strings.TrimPrefix(st.ProfileID, "pp:")
				}
				for i := range ppItems {
					it := &ppItems[i]
					// Включённый профиль — стандартный чекбокс пункта меню.
					want := it.ppID == ppRunningID
					if want != it.checked {
						it.checked = want
						if want {
							it.item.Check()
						} else {
							it.item.Uncheck()
						}
					}
				}
			}
		}

		var wantIcon, wantTooltip, wantStatus string
		switch {
		case err != nil:
			wantIcon = "err"
			if runtime.GOOS == "windows" {
				wantTooltip = "Fluffify — демон не запущен: запусти Fluffify.exe (UAC) или «Демон от администратора»"
			} else {
				wantTooltip = "Fluffify — нет связи с демоном"
			}
			wantStatus = "✕ Демон не запущен"
		case actionErr != "":
			wantIcon = "err"
			wantTooltip = "Fluffify — " + actionErr
			wantStatus = "✕ Ошибка"
		case st != nil && st.Running:
			name := uiutil.Display(st.Profile)
			if name == "" {
				name = "active"
			}
			mode := strings.ToUpper(st.Mode)
			wantIcon = "on"
			wantTooltip = fmt.Sprintf("Fluffify — %s (%s)", name, mode)
			wantStatus = fmt.Sprintf("● %s (%s)", name, mode)
		default:
			wantIcon = "off"
			wantTooltip = "Fluffify — отключено"
			wantStatus = "○ Отключено"
		}

		if wantIcon != lastIconState {
			lastIconState = wantIcon
			switch wantIcon {
			case "on":
				systray.SetIcon(iconOn)
			case "err":
				systray.SetIcon(iconErr)
			default:
				systray.SetIcon(iconOff)
			}
		}
		if wantTooltip != lastTooltip {
			lastTooltip = wantTooltip
			systray.SetTooltip(wantTooltip)
		}
		if wantStatus != lastStatusTitle {
			lastStatusTitle = wantStatus
			mStatus.SetTitle(wantStatus)
		}
	}

	connectProfile := func(prof *config.Profile) {
		store, err := config.Load()
		if err != nil {
			actionErr = "не удалось прочитать настройки: " + err.Error()
			return
		}
		if prof == nil {
			prof = store.ActiveProfile()
		}
		if prof == nil && len(store.Profiles) > 0 {
			prof = &store.Profiles[0]
		}
		if prof == nil {
			actionErr = "нет ни одного сервера — добавь подписку или ключ"
			return
		}
		// Демон должен работать: в Windows без прав он не поднимается сам,
		// поэтому чиним его явным действием пользователя (запрос UAC) и
		// подключаем выбранный сервер сразу после успеха.
		if _, err := client.Status(); err != nil {
			if runtime.GOOS == "windows" {
				pendingConnect = prof
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
					elevateCh <- daemon.StartElevated(ctx, socketPath)
					cancel()
				}()
				return
			}
			ensureDaemon(socketPath)
		}
		res, err := generator.BuildForProfile(store, prof)
		if err != nil {
			actionErr = err.Error()
			return
		}
		_, err = client.Start(ipc.StartRequest{
			Profile:   prof.Name,
			ProfileID: prof.ID,
			Mode:      store.Settings.Mode,
			TUNName:   store.Settings.TUNInterface,
			SocksAddr: res.SocksAddr,
			HTTPAddr:  res.HTTPAddr,
			Mixed:     res.Mixed,
			ProxyAuth: res.ProxyAuth,
			AssetDir:  res.AssetDir,
			Config:    json.RawMessage(res.Config),
		})
		if err == nil {
			store.Settings.ActiveProfileID = prof.ID
			// Нода стала последней активной — сбрасываем профиль прокси,
			// иначе автоподключение поднимет его вместо выбранной ноды.
			store.Settings.ActiveProxyProfileID = ""
			_ = store.Save()
			actionErr = ""
			applog.Event("connect via tray", "profile", prof.Name, "mode", store.Settings.Mode)
		} else {
			actionErr = err.Error()
			applog.Fail("tray connect failed", err, "profile", prof.Name)
		}
	}

	connectProxyProfile := func(pp *config.ProxyProfile) {
		store, err := config.Load()
		if err != nil {
			actionErr = "не удалось прочитать настройки: " + err.Error()
			return
		}
		// Демон должен работать: в Windows без прав он не поднимается сам —
		// запрашиваем UAC, как при подключении сервера.
		if _, err := client.Status(); err != nil {
			if runtime.GOOS == "windows" {
				pendingPP = pp
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
					elevateCh <- daemon.StartElevated(ctx, socketPath)
					cancel()
				}()
				return
			}
			ensureDaemon(socketPath)
		}
		res, err := generator.BuildProfileConfig(store, pp)
		if err != nil {
			actionErr = err.Error()
			return
		}
		_, err = client.Start(ipc.StartRequest{
			Profile:   pp.Name,
			ProfileID: "pp:" + pp.ID,
			Mode:      store.Settings.Mode,
			TUNName:   store.Settings.TUNInterface,
			SocksAddr: res.SocksAddr,
			HTTPAddr:  res.HTTPAddr,
			Mixed:     res.Mixed,
			ProxyAuth: res.ProxyAuth,
			AssetDir:  res.AssetDir,
			Config:    json.RawMessage(res.Config),
		})
		if err == nil {
			actionErr = ""
			applog.Event("connect proxy profile via tray", "profile", pp.Name, "mode", store.Settings.Mode)
		} else {
			actionErr = err.Error()
			applog.Fail("tray proxy profile connect failed", err, "profile", pp.Name)
		}
	}

	setMode := func(mode string) {
		store, err := config.Load()
		if err != nil || store.Settings.Mode == mode {
			return
		}
		store.Settings.Mode = mode
		_ = store.Save()
		if st, err := client.Status(); err == nil && st != nil && st.Running {
			connectProfile(nil)
		}
		syncUI()
	}

	setRouting := func(profileID string) {
		store, err := config.Load()
		if err != nil {
			return
		}
		if profileID == "" {
			if !store.Routing.Enabled {
				return
			}
			store.Routing.Enabled = false
		} else {
			if store.Routing.Enabled && store.Routing.ActiveProfileID == profileID {
				return
			}
			store.Routing.Enabled = true
			store.Routing.ActiveProfileID = profileID
		}
		_ = store.Save()
		if st, err := client.Status(); err == nil && st != nil && st.Running {
			connectProfile(nil)
		}
		syncUI()
	}

	syncUI()

	go func() {
		for range mElevate.ClickedCh {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			err := daemon.RestartElevated(ctx, socketPath)
			cancel()
			elevateCh <- err
		}
	}()

	go func() {
		ticker := time.NewTicker(1500 * time.Millisecond)
		defer ticker.Stop()

		for {
			select {
			case <-ticker.C:
				syncUI()

			case <-mConnect.ClickedCh:
				// Активный сервер уже подключён — переподключим его (свежий
				// конфиг), иначе просто подключим.
				connectProfile(nil)
				syncUI()

			case <-mStop.ClickedCh:
				// Остановить ядро; если демон не отвечает — ничего не трогаем:
				// при выключенном VPN «Остановить» — но-оп, без ложной ошибки.
				if st, err := client.Status(); err == nil && st != nil && st.Running {
					if _, stopErr := client.Stop(); stopErr == nil {
						applog.Event("disconnect via tray")
						actionErr = ""
					} else {
						actionErr = stopErr.Error()
					}
				}
				syncUI()

			case err := <-elevateCh:
				if err != nil {
					actionErr = err.Error()
				} else {
					actionErr = ""
				}
				if pendingPP != nil {
					pp := pendingPP
					pendingPP = nil
					connectProxyProfile(pp)
					syncUI()
					continue
				}
				if pendingConnect != nil {
					prof := pendingConnect
					pendingConnect = nil
					connectProfile(prof)
					return
				}
				syncUI()

			case <-mReconnect.ClickedCh:
				// Мягкий перезапуск Xray: конфиг заново собирается из store,
				// поэтому свежие ноды и правила подхватываются сразу.
				connectProfile(nil)
				syncUI()

			case profID := <-selectProfCh:
				// За время подключения могли накопиться ещё клики — берём только
				// последний, иначе трей «догонял» старые выборы один за другим.
			drainProf:
				for {
					select {
					case next := <-selectProfCh:
						profID = next
					default:
						break drainProf
					}
				}
				// Список читаем заново: сервера могли добавить в TUI,
				// пока трей работал.
				if store, loadErr := config.Load(); loadErr == nil {
					for i := range store.Profiles {
						if store.Profiles[i].ID == profID {
							prof := store.Profiles[i]
							connectProfile(&prof)
							break
						}
					}
				}
				syncUI()

			case ppID := <-selectPPCh:
			drainPP:
				for {
					select {
					case next := <-selectPPCh:
						ppID = next
					default:
						break drainPP
					}
				}
				// Список читаем заново: профили могли изменить в TUI, пока
				// трей работал. Активный профиль кликом выключается.
				if pps, loadErr := config.LoadProxyProfiles(); loadErr == nil {
					for i := range pps {
						if pps[i].ID == ppID {
							pp := pps[i]
							if st, stErr := client.Status(); stErr == nil && st != nil &&
								st.Running && st.ProfileID == "pp:"+pp.ID {
								if _, stopErr := client.Stop(); stopErr == nil {
									actionErr = ""
									applog.Event("disconnect proxy profile via tray", "profile", pp.Name)
								} else {
									actionErr = stopErr.Error()
								}
							} else {
								connectProxyProfile(&pp)
							}
							break
						}
					}
				}
				syncUI()

			case rpID := <-selectRoutingCh:
			drainRouting:
				for {
					select {
					case next := <-selectRoutingCh:
						rpID = next
					default:
						break drainRouting
					}
				}
				setRouting(rpID)

			case rpID := <-selectRoutingProfCh:
			drainRoutingProf:
				for {
					select {
					case next := <-selectRoutingProfCh:
						rpID = next
					default:
						break drainRoutingProf
					}
				}
				// Профиль роутинга могли удалить/переименовать в TUI, пока
				// трей работал — проверяем по ID из свежего store.
				if store, loadErr := config.Load(); loadErr == nil {
					for i := range store.Routing.Profiles {
						if store.Routing.Profiles[i].ID == rpID {
							setRouting(rpID)
							break
						}
					}
				}

			case <-mOpen.ClickedCh:
				openTUIWindow()

			case <-mModeTUN.ClickedCh:
				setMode(config.ModeTUN)

			case <-mModeProxy.ClickedCh:
				setMode(config.ModeProxy)

			case <-mQuit.ClickedCh:
				shutdownAll(client)
				return
			}
		}
	}()
}

func openTUIWindow() {
	exe, err := osutil.MainExe()
	if err != nil {
		exe = osutil.SelfName()
	}
	cmd := exec.Command(exe, "open")
	_ = cmd.Start()
}

// --- Рендер символической SVG-иконки с системным акцентом KDE ---

var (
	reHighlightRule    = regexp.MustCompile(`(?s)\.ColorScheme-Highlight\s*\{[^}]*\}`)
	reCurrentColorCSS  = regexp.MustCompile(`(?i)fill\s*:\s*currentColor`)
	reCurrentColorAttr = regexp.MustCompile(`(?i)fill\s*=\s*"currentColor"`)
	reWhiteFillCSS     = regexp.MustCompile(`(?i)fill\s*:\s*#(?:ffffff|fff)\b`)
)

func loadSymbolicSVG() []byte {
	home := userHomeDir()
	candidates := []string{
		filepath.Join(home, "xray-tui", "logo", "fluffify-symbolic.svg"),
		filepath.Join(home, ".local", "share", "icons", "hicolor", "symbolic", "apps", "fluffify-symbolic.svg"),
		"/usr/share/icons/hicolor/symbolic/apps/fluffify-symbolic.svg",
	}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "logo", "fluffify-symbolic.svg"))
	}

	for _, p := range candidates {
		if data, err := os.ReadFile(p); err == nil && len(data) > 0 {
			return data
		}
	}
	return []byte(defaultSymbolicSVG)
}

func colorizeSVG(raw []byte, hexColor string, opacity float64) []byte {
	s := string(raw)
	opStr := fmt.Sprintf("%.2f", opacity)
	changed := false

	if reHighlightRule.MatchString(s) {
		s = reHighlightRule.ReplaceAllString(s, fmt.Sprintf(".ColorScheme-Highlight { color: %s; }", hexColor))
		changed = true
	}
	if reCurrentColorCSS.MatchString(s) {
		s = reCurrentColorCSS.ReplaceAllString(s, fmt.Sprintf("fill:%s;fill-opacity:%s", hexColor, opStr))
		changed = true
	}
	if reCurrentColorAttr.MatchString(s) {
		s = reCurrentColorAttr.ReplaceAllString(s, fmt.Sprintf(`fill="%s" fill-opacity="%s"`, hexColor, opStr))
		changed = true
	}
	if !changed && reWhiteFillCSS.MatchString(s) {
		s = reWhiteFillCSS.ReplaceAllString(s, fmt.Sprintf("fill:%s;fill-opacity:%s", hexColor, opStr))
	}
	return []byte(s)
}

func renderSVGToPNG(svgBytes []byte) []byte {
	pngMagic := []byte{0x89, 'P', 'N', 'G'}

	tryCmd := func(name string, args ...string) []byte {
		if _, err := exec.LookPath(name); err != nil {
			return nil
		}
		cmd := exec.Command(name, args...)
		cmd.Stdin = bytes.NewReader(svgBytes)
		out, err := cmd.Output()
		if err == nil && bytes.HasPrefix(out, pngMagic) {
			return out
		}
		return nil
	}

	if out := tryCmd("rsvg-convert", "-w", "64", "-h", "64", "-f", "png"); out != nil {
		return out
	}
	if out := tryCmd("magick", "-background", "none", "svg:-", "-resize", "64x64", "png:-"); out != nil {
		return out
	}
	if out := tryCmd("inkscape", "--pipe", "--export-type=png", "--export-filename=-", "-w", "64", "-h", "64"); out != nil {
		return out
	}
	return nil
}

func userHomeDir() string {
	if h, err := os.UserHomeDir(); err == nil {
		return h
	}
	return os.Getenv("HOME")
}

func fileModTime(path string) time.Time {
	if info, err := os.Stat(path); err == nil {
		return info.ModTime()
	}
	return time.Time{}
}

// makeFallbackIconPNG используется только если в системе нет ни rsvg-convert, ни magick, ни inkscape.
func makeFallbackIconPNG(state string) []byte {
	const sz = 32
	const r = 7
	img := image.NewNRGBA(image.Rect(0, 0, sz, sz))

	inRoundedRect := func(x, y int) bool {
		if x < 2 || x >= sz-2 || y < 2 || y >= sz-2 {
			return false
		}
		cx, cy := 0, 0
		if x < 2+r {
			cx = 2 + r
		} else if x >= sz-2-r {
			cx = sz - 3 - r
		}
		if y < 2+r {
			cy = 2 + r
		} else if y >= sz-2-r {
			cy = sz - 3 - r
		}
		if cx != 0 && cy != 0 {
			dx, dy := x-cx, y-cy
			return dx*dx+dy*dy <= r*r
		}
		return true
	}

	for y := 0; y < sz; y++ {
		for x := 0; x < sz; x++ {
			if !inRoundedRect(x, y) {
				continue
			}
			var c color.NRGBA
			switch state {
			case "on":
				c = color.NRGBA{R: 61, G: 174, B: 233, A: 255}
			case "err":
				c = color.NRGBA{R: 255, G: 0, B: 0, A: 255}
			default:
				c = color.NRGBA{R: 92, G: 92, B: 104, A: 255}
			}
			img.SetNRGBA(x, y, c)
		}
	}

	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

const defaultSymbolicSVG = `<?xml version="1.0" encoding="UTF-8" standalone="no"?>
<svg width="512" height="512" viewBox="0 0 512 512" version="1.1" xmlns="http://www.w3.org/2000/svg">
  <defs>
    <style id="current-color-scheme" type="text/css">
      .ColorScheme-Highlight { color: #3daee9; }
    </style>
  </defs>
  <g id="layer2">
    <path
       id="text8"
       class="ColorScheme-Highlight"
       style="fill:currentColor"
       d="M 409.48331 88.17918 L 409.48331 99.629553 L 347.95298 99.629553 L 347.95298 129.09985 L 372.70093 129.09985 L 372.70093 118.10549 L 390.32865 118.10549 C 387.61657 127.87761 380.66654 133.22247 347.27388 136.12356 C 351.17251 139.78811 356.08891 146.50584 358.12298 151.54458 L 358.12298 169.56266 L 374.73411 169.56266 L 374.73411 178.8757 L 344.39286 178.8757 L 344.39286 198.26737 L 394.90535 198.26737 C 378.8023 204.9857 359.30965 209.87128 340.664 212.00893 C 345.57967 217.04768 350.66467 224.98922 353.54627 230.63873 C 371.68339 227.12687 391.34533 221.01836 408.29592 213.07852 C 411.68603 218.72802 415.58575 227.43105 416.77229 233.38593 C 431.01079 233.38593 442.19705 233.08079 450.50284 230.027 C 459.14763 227.1259 461.69148 221.62877 461.69148 211.0932 L 461.69148 198.26737 L 500.16749 198.26737 L 500.16749 178.8757 L 461.69148 178.8757 L 461.69148 169.56266 L 489.4892 169.56266 L 489.4892 151.54458 L 368.29297 151.54458 C 403.55019 145.89509 412.87236 135.35938 416.60148 118.10549 L 425.07785 118.10549 L 425.07785 127.26653 C 425.07785 142.99353 429.31582 148.33766 449.31751 148.33766 L 464.06421 148.33766 C 477.62468 148.33766 483.38802 144.2157 485.59159 130.01558 L 480.67534 128.94599 L 496.43863 128.94599 L 496.43863 99.629553 L 434.9083 99.629553 L 434.9083 88.17918 L 409.48331 88.17918 z M 82.183117 90.411048 L 30.857769 400.03084 L 114.8086 400.03084 L 132.26345 294.05233 L 252.78676 294.05233 L 263.79842 227.97309 L 143.27512 227.97309 L 154.91238 158.15306 L 288.7357 158.15306 L 299.95521 90.411048 L 82.183117 90.411048 z M 449.655 118.10549 L 470.33454 118.10549 L 470.33454 125.58707 C 468.46997 124.82362 466.60689 124.06118 465.42035 123.29774 C 464.91183 130.01606 464.06274 131.38918 461.18113 131.38918 L 453.55466 131.38918 C 450.16455 131.38918 449.655 131.08445 449.655 127.11453 L 449.655 118.10549 z M 398.97376 169.56266 L 437.28102 169.56266 L 437.28102 178.8757 L 398.97376 178.8757 L 398.97376 169.56266 z M 433.72297 198.26737 L 437.28102 198.26737 L 437.28102 210.48333 C 437.28102 212.77367 436.26448 213.38438 433.04387 213.38438 C 429.82326 213.38438 417.78878 213.38458 408.63547 212.92652 C 417.95829 208.49853 426.60373 203.6115 433.72297 198.26737 z M 366.74751 255.88627 L 350.30513 269.47583 C 359.45845 274.97264 370.98655 283.21731 376.07172 289.0195 L 393.69944 274.05635 C 387.93625 268.25416 375.90083 260.61964 366.74751 255.88627 z M 479.46943 257.26172 C 459.29823 260.92627 426.07501 262.91095 396.92001 263.52171 C 398.95407 267.33894 401.32774 274.21025 401.83626 278.33286 C 412.00661 278.33286 422.68527 278.0272 433.53364 277.56913 L 433.53364 282.60752 L 390.47887 282.60752 L 390.47887 298.79227 L 420.48057 298.79227 C 410.64922 304.74715 397.42924 309.63273 384.37729 312.53383 C 389.12346 316.19837 395.39508 323.37535 398.61569 328.10871 L 402.34456 326.88711 L 402.34456 338.33934 L 417.09126 338.33934 C 414.71818 348.8749 408.44739 355.44035 388.4457 359.86834 C 392.17483 363.07482 396.75015 368.87721 399.29273 373.45789 C 393.19052 371.32024 388.44444 367.80815 385.05433 362.7694 L 385.05433 324.13806 L 343.5265 324.13806 L 343.5265 344.44732 L 360.98547 344.44732 L 360.98547 364.143 C 353.86622 368.57099 346.06828 372.8471 339.11854 376.35895 L 350.81548 398.95754 C 359.96879 392.3919 367.42553 386.89484 374.54478 381.24533 C 385.39315 393.00241 398.95324 396.97181 419.12443 397.88795 C 440.14317 398.6514 474.21454 398.34506 495.57226 397.27623 C 496.75881 390.86327 500.48871 380.48079 503.20079 375.28936 C 478.96146 377.27432 440.1437 377.73227 419.46398 376.96882 C 413.87029 376.66344 408.95493 376.05349 404.71728 375.13736 C 429.12613 367.65558 436.92313 355.74592 439.63523 338.33934 L 446.92421 338.33934 C 445.73766 343.07271 444.38189 347.50062 443.19534 351.16516 L 464.55192 351.16516 L 465.57057 347.80624 L 473.87614 347.80624 C 473.02861 352.99767 472.01085 355.59259 470.82431 356.66142 C 469.46826 357.88294 467.94235 358.03502 465.39977 358.03502 C 462.51816 358.03502 456.24645 357.88322 449.80522 357.42515 C 452.68683 361.85313 455.06156 368.57115 455.40057 373.6099 C 463.70636 373.91528 471.50346 373.76211 476.08012 373.30404 C 481.3348 372.84597 485.91105 371.62482 489.47068 368.26565 C 493.53882 364.44842 495.57311 356.05021 496.75966 339.40708 C 497.09867 337.11674 497.4367 332.68923 497.4367 332.68923 L 469.46818 332.68923 L 471.8409 322.30659 L 413.53114 322.30659 C 420.65039 318.94742 427.43144 314.82517 433.53364 310.24449 L 433.53364 320.16926 L 456.92546 320.16926 L 456.92546 309.78663 C 466.41779 316.81034 477.77402 322.76421 489.63942 326.12338 C 492.86004 321.23732 499.13166 313.90787 503.87783 310.09064 C 491.33439 307.95299 478.79046 303.83101 469.12863 298.79227 L 499.64067 298.79227 L 499.64067 282.60752 L 456.92546 282.60752 L 456.92546 276.04167 C 470.31642 274.97285 483.0295 273.44612 494.04738 271.46115 L 479.46943 257.26172 z M 359.45853 285.96644 L 343.3557 300.16587 C 352.84802 305.3573 364.8842 313.29817 370.13888 318.94767 L 387.42705 303.37279 C 381.32484 297.72328 368.78136 290.54712 359.45853 285.96644 z "
       transform="scale(0.94910004,1.0536297)" />
  </g>
</svg>`

func shutdownAll(client *ipc.Client) {
	applog.Event("tray shutdown")
	if client != nil {
		_, _ = client.Stop()
	}

	// Штатно останавливаем автозапуск, чтобы systemd не перезапустил демон
	autostart.Stop()

	// Завершаем оставшиеся процессы этого бинарника (ручной daemon и открытые окна TUI)
	terminateSiblingProcs()

	// Страховка на случай, если systray.Quit() подвиснет на DBus
	time.AfterFunc(2*time.Second, func() {
		os.Exit(0)
	})
	systray.Quit()
}
