//go:build windows

package osutil

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32                = windows.NewLazySystemDLL("user32.dll")
	kernel32              = windows.NewLazySystemDLL("kernel32.dll")
	getConsoleWindow      = kernel32.NewProc("GetConsoleWindow")
	getConsoleProcessList = kernel32.NewProc("GetConsoleProcessList")
	showWindow            = user32.NewProc("ShowWindow")
	allocConsole          = kernel32.NewProc("AllocConsole")
	attachConsole         = kernel32.NewProc("AttachConsole")
	getStdHandle          = kernel32.NewProc("GetStdHandle")
)

const (
	attachParentProcess = ^uintptr(0)  // ATTACH_PARENT_PROCESS = DWORD_PTR(-1)
	stdInputHandle      = ^uintptr(9)  // STD_INPUT_HANDLE  = -10
	stdOutputHandle     = ^uintptr(10) // STD_OUTPUT_HANDLE = -11
	stdErrorHandle      = ^uintptr(11) // STD_ERROR_HANDLE  = -12
)

// SetupConsoleFor готовит консоль под режим запуска. Бинарник собран с
// GUI-подсистемой (без -H=windowsgui консольный exe вспыхивает окном при
// автозапуске из реестра и в трее), поэтому: фоновые режимы и интерактивные
// консоль не создают здесь вовсе (TUI выделяет её в последний момент через
// EnsureInteractiveConsole — окно появляется ровно к старту интерфейса),
// а CLI-команды присоединяются к консоли терминала, откуда их запустили.
func SetupConsoleFor(cmd string) {
	switch cmd {
	case "tray", "daemon", "daemon-hidden", "open", "win", "tui":
		return
	default:
		attachParentConsole()
	}
}

// EnsureInteractiveConsole выделяет консоль для TUI, если её нет.
func EnsureInteractiveConsole() { ensureConsole() }

// ensureConsole выделяет новую консоль, если её нет (запуск двойным кликом
// или cmd start от LaunchWindow), и привязывает к ней стандартные потоки.
func ensureConsole() {
	if hwnd, _, _ := getConsoleWindow.Call(); hwnd != 0 {
		return
	}
	if ret, _, _ := allocConsole.Call(); ret == 0 {
		return // консоль уже есть или недоступна
	}
	redirectStdHandles()
}

// attachParentConsole присоединяет процесс к консоли родительского терминала
// (cmd/PowerShell), чтобы CLI-команды печатали вывод как раньше.
func attachParentConsole() {
	if hwnd, _, _ := getConsoleWindow.Call(); hwnd != 0 {
		return
	}
	if ret, _, _ := attachConsole.Call(attachParentProcess); ret == 0 {
		return // родитель без консоли — вывод некуда вести
	}
	redirectStdHandles()
}

// redirectStdHandles пересоздаёт os.Stdin/Stdout/Stderr на хэндлах текущей
// (новой или присоединённой) консоли: Go-глобалы привязаны к хэндлам на
// старте процесса и без этого указывают в никуда.
func redirectStdHandles() {
	if f := newStdFile(stdInputHandle, "stdin"); f != nil {
		os.Stdin = f
	}
	if f := newStdFile(stdOutputHandle, "stdout"); f != nil {
		os.Stdout = f
	}
	if f := newStdFile(stdErrorHandle, "stderr"); f != nil {
		os.Stderr = f
	}
}

func newStdFile(which uintptr, name string) *os.File {
	h, _, _ := getStdHandle.Call(which)
	if h == 0 || h == ^uintptr(0) {
		return nil
	}
	return os.NewFile(h, name)
}

// HideConsole прячет консольное окно процесса. Нужно для трея, который
// автозапуск стартует из реестра: консольный бинарник иначе оставляет окно.
func HideConsole() {
	hwnd, _, _ := getConsoleWindow.Call()
	if hwnd != 0 {
		showWindow.Call(hwnd, windows.SW_HIDE)
	}
}

// HideConsoleIfOwned прячет консоль только если процесс — единственный её
// владелец, то есть программу запустили двойным кликом, а не из терминала.
func HideConsoleIfOwned() {
	var pids [2]uint32
	n, _, _ := getConsoleProcessList.Call(uintptr(unsafe.Pointer(&pids[0])), 2)
	if n == 1 {
		HideConsole()
	}
}
