//go:build windows

package tray

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"

	"xray-tui/internal/osutil"
)

// terminateSiblingProcs завершает процессы приложения (Fluffify и старое
// имя xray-tui) и ядро Xray: все процессы «Выйти» должны быть погашены.
// taskkill по имени образа задел бы и текущий процесс, поэтому свой PID
// исключаем фильтром только для своего имени.
func terminateSiblingProcs() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	name := filepath.Base(exe)
	if name == "" || name == "." {
		name = osutil.SelfName()
	}

	// Ядро и старые имена приложения гасим без исключений — это не наш процесс.
	for _, image := range []string{"xray.exe", "xray-tui.exe"} {
		kill := exec.Command("taskkill", "/F", "/IM", image)
		osutil.HideChildConsole(kill)
		_ = kill.Run()
	}

	// Демоны и окна TUI: свой PID исключаем.
	kill := exec.Command("taskkill", "/F", "/IM", name,
		"/FI", "PID ne "+strconv.Itoa(os.Getpid()))
	osutil.HideChildConsole(kill)
	_ = kill.Run()
}
