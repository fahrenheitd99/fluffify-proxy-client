//go:build windows

package autostart

import (
	"strings"

	"xray-tui/internal/osutil"

	"golang.org/x/sys/windows/registry"
)

const (
	runKeyPath = `Software\Microsoft\Windows\CurrentVersion\Run`
	valueName  = "Fluffify"
)

// Enabled сообщает, есть ли наш ярлык в HKCU\...\Run.
func Enabled() bool {
	return Mode() != ""
}

// SupportsModes — Windows поддерживает два режима автозапуска:
// «в трее» (без окон) и «с окном» (открыть интерфейс при входе).
func SupportsModes() bool { return true }

// Mode возвращает текущий режим автозапуска:
// "" — выключен, "tray" — трей без окна, "open" — открыть интерфейс.
func Mode() string {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKeyPath, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	v, _, err := k.GetStringValue(valueName)
	if err != nil || v == "" {
		return ""
	}
	switch {
	case strings.HasSuffix(strings.TrimSpace(v), " open"):
		return "open"
	case strings.HasSuffix(strings.TrimSpace(v), " tray"):
		return "tray"
	}
	return ""
}

// SetMode включает автозапуск в заданном режиме ("tray", "open")
// или выключает его ("").
func SetMode(mode string) error {
	if mode != "tray" && mode != "open" {
		mode = ""
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKeyPath, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()

	if mode == "" {
		_ = k.DeleteValue(valueName)
		return nil
	}

	exe, err := osutil.MainExe()
	if err != nil {
		return err
	}
	return k.SetStringValue(valueName, `"`+exe+`" `+mode)
}

// Set включает или выключает автозапуск (совместимость: трей без окна).
func Set(enable bool) error {
	if enable {
		return SetMode("tray")
	}
	return SetMode("")
}

// Start: на Windows демон поднимает сам трей, отдельной службы нет.
func Start() bool { return false }

// Stop: нечего останавливать — автозапуск срабатывает только при входе в систему.
func Stop() {}
