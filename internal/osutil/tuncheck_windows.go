//go:build windows

package osutil

// TUNStartupProblem: в Windows TUN создаёт виртуальный адаптер — доступен
// только демону с правами администратора (UAC); файловых capabilities,
// как в Linux, здесь нет. Ядро на Windows встроено и не скачается.
func TUNStartupProblem(string) string {
	if IsElevated() {
		return ""
	}
	return "TUN требует прав администратора — перезапусти демон командой: " + SelfName() + " restart-admin"
}
