//go:build linux

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"xray-tui/internal/autostart"
	"xray-tui/internal/ipc"
	"xray-tui/internal/osutil"
)

// runTUNSetup проверяет готовность TUN; с --install ставит system-юнит
// демона (pkexec):
//
//	xray-tui tun-setup            — диагностика
//	xray-tui tun-setup --install  — установка system-юнита fluffify-daemon
//
// Код выхода 1, если TUN не готов.
func runTUNSetup(args []string) error {
	install := false
	for _, a := range args {
		if a == "--install" {
			install = true
		}
	}

	xrayPath := osutil.ResolveBinary("xray")
	if !filepath.IsAbs(xrayPath) {
		return fmt.Errorf("ядро xray не найдено: %s", osutil.CoreInstallHint())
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
		fmt.Println("System-юнит fluffify-daemon@<uid> и polkit-правило установлены.")
		fmt.Println("Демон запускается через юнит и получает CAP_NET_ADMIN/CAP_NET_RAW.")
		return nil
	}

	var problems []string

	// Демон отвечает — его готовность первична: юнит-демон имеет капы,
	// которых нет у текущего CLI-процесса. tun_ready появляется только в
	// новых версиях IPC, поэтому для старых демонов проверяем капы процесса
	// напрямую (MainPID юнита → /proc).
	if st, err := ipc.NewClient(ipc.DefaultSocketPath()).Status(); err == nil {
		if st.TunReady || autostart.SystemDaemonHasCaps() {
			fmt.Println("TUN готов.")
			return nil
		}
		if autostart.SystemDaemonUnitAvailable() {
			problems = append(problems, "демон запущен без CAP_NET_ADMIN: "+
				"systemctl restart "+autostart.SystemUnitInstance())
		}
	}

	if _, err := os.Stat("/sys/class/misc/tun"); err != nil {
		problems = append(problems, "модуль ядра tun не загружен: "+
			"sudo modprobe tun && echo tun | sudo tee /etc/modules-load.d/tun.conf")
	}
	if problem := osutil.TUNStartupProblem(xrayPath); problem != "" {
		if autostart.SystemDaemonUnitAvailable() {
			// Юнит уже обеспечивает права демона — setcap и установка не нужны.
			problems = append(problems, "демон не запущен: запусти приложение или systemctl start "+autostart.SystemUnitInstance())
		} else {
			problems = append(problems, problem)
		}
	}

	if len(problems) == 0 {
		fmt.Println("TUN готов.")
		return nil
	}
	return errors.New("TUN не готов:\n- " + strings.Join(problems, "\n- "))
}
