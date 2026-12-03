//go:build linux

package main

import (
	"fmt"
	"os"
	"path/filepath"

	"xray-tui/internal/autostart"
	"xray-tui/internal/osutil"
)

// runTUNSetup диагностирует TUN-окружение, а с --install чинит его сам:
//
//	xray-tui tun-setup            — проверка: модуль tun, ядро, права
//	xray-tui tun-setup --install  — установка system-юнита fluffify-daemon
//	                                (pkexec, один запрос пароля)
//
// Без --install систему ничего не меняет — только печатает разовые команды.
func runTUNSetup(args []string) error {
	install := false
	for _, a := range args {
		if a == "--install" {
			install = true
		}
	}

	xrayPath := osutil.ResolveBinary("xray")
	if !filepath.IsAbs(xrayPath) {
		return fmt.Errorf("ядро xray не найдено: поставь пакет xray (в Arch он есть только в AUR) или запусти приложение — оно скачает ядро само в %s", osutil.UserCoreDir())
	}
	if resolved, err := filepath.EvalSymlinks(xrayPath); err == nil {
		if _, err := os.Stat(resolved); err == nil {
			xrayPath = resolved
		}
	}

	if install {
		if err := autostart.InstallSystemDaemonUnit(); err != nil {
			return err
		}
		fmt.Println("System-юнит fluffify-daemon@<user> установлен: демон получит")
		fmt.Println("CAP_NET_ADMIN/CAP_NET_RAW, TUN и DNS заработают без setcap.")
		fmt.Println("Перезапусти приложение — демон поднимется через юнит.")
		return nil
	}

	var problems []string
	if _, err := os.Stat("/sys/class/misc/tun"); err != nil {
		problems = append(problems, "загрузить модуль ядра tun и включить его при старте системы:\n"+
			"    sudo modprobe tun\n"+
			"    echo tun | sudo tee /etc/modules-load.d/tun.conf")
	}
	if problem := osutil.TUNStartupProblem(xrayPath); problem != "" {
		// TUNStartupProblem уже содержит полную инструкцию: юнит через
		// «tun-setup --install» или setcap на бинарнике ядра.
		problems = append(problems, problem)
	}

	if len(problems) == 0 {
		if autostart.SystemDaemonUnitAvailable() {
			fmt.Println("TUN готов: system-юнит fluffify-daemon установлен, модуль tun загружен.")
		} else {
			fmt.Printf("TUN готов: модуль tun загружен, права на %s есть.\n", xrayPath)
		}
		return nil
	}

	fmt.Println("Для TUN нужно сделать разовые настройки системы (после этого перезапусти демон):")
	for _, p := range problems {
		fmt.Println("- " + p)
	}
	return nil
}
