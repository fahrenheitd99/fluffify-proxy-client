//go:build !windows

package tray

// waitForTaskbar — no-op: на Linux/Unix панель задач уже существует, когда
// доступен StatusNotifierHost, гонки с запуском рабочего стола нет.
func waitForTaskbar() {}
