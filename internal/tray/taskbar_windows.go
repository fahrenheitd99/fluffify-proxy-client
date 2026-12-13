//go:build windows

package tray

import (
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var user32DLL = windows.NewLazySystemDLL("user32.dll")

var findWindow = user32DLL.NewProc("FindWindowW")

// classShellTrayWnd — класс окна панели задач Windows (explorer.exe).
const classShellTrayWnd = "Shell_TrayWnd"

// waitForTaskbar ждёт появления панели задач: при автозапуске из реестра трей
// стартует раньше explorer.exe, и иконка, поставленная до создания таскбара,
// не появляется вовсе (приложение «мигнуло консолью и всё»). Пока таскбар не
// найден, поллим по 250 мс, максимум 15 с; на живой системе это мгновенно.
func waitForTaskbar() {
	cls, err := windows.UTF16PtrFromString(classShellTrayWnd)
	if err != nil {
		return
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if ret, _, _ := findWindow.Call(uintptr(unsafe.Pointer(cls)), 0); ret != 0 {
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
}
