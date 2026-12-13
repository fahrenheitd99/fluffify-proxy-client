//go:build windows

package tui

import (
	"errors"

	"xray-tui/internal/osutil"
)

// HasGUI: на Windows графическая сессия есть всегда, если запущен explorer.
func HasGUI() bool { return true }

// LaunchWindow открывает TUI в новой вкладке Windows Terminal (принудительно:
// поддерживаемый терминал ищется в PATH и в Store-псевдонимах). Параметры
// cols/lines/preferredTerm — только для Unix-реализации.
func LaunchWindow(_, _ int, _ string) error {
	if osutil.OpenTUIWindow() {
		return nil
	}
	return errors.New("windows terminal не найден")
}
