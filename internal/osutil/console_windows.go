//go:build windows

package osutil

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var user32DLL = windows.NewLazySystemDLL("user32.dll")

var messageBox = user32DLL.NewProc("MessageBoxW")

var attachConsole = windows.NewLazySystemDLL("kernel32.dll").NewProc("AttachConsole")

var createFileW = windows.NewLazySystemDLL("kernel32.dll").NewProc("CreateFileW")

var setStdHandle = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetStdHandle")

const (
	mbIconError   = 0x10
	mbSystemModal = 0x1000
	mbTopmost     = 0x40000

	attachParentPS = ^uintptr(2) // ATTACH_PARENT_PROCESS

	stdInput  = ^uintptr(10) // STD_INPUT_HANDLE  = (DWORD)-10
	stdOutput = ^uintptr(11) // STD_OUTPUT_HANDLE = (DWORD)-11
	stdError  = ^uintptr(12) // STD_ERROR_HANDLE  = (DWORD)-12
)

// SetupConsoleFor готовит консоль под режим запуска. Бинарник собран с
// GUI-подсистемой (без -H=windowsgui консольный exe вспыхивает окном при
// автозапуске из реестра и в трее), поэтому: фоновые режимы и интерактивные
// консоль не создают вовсе — TUI сам решает, где жить (EnsureTUIConsole:
// либо консоль родительского терминала, либо новая вкладка Windows
// Terminal), а CLI-команды присоединяются к консоли терминала, откуда их
// запустили.
func SetupConsoleFor(cmd string) {
	switch cmd {
	case "tray", "daemon", "daemon-hidden", "open", "win", "tui":
		return
	default:
		attachParentConsole()
	}
}

// attachParentConsole присоединяет процесс к консоли родительского
// терминала (запуск из PowerShell/cmd/Windows Terminal). Возвращает true,
// если консоль есть и стандартные потоки привязаны к ней.
func attachParentConsole() bool {
	if r, _, _ := attachConsole.Call(attachParentPS); r == 0 {
		return false
	}
	redirectStdHandles()
	return true
}

// redirectStdHandles перепривязывает стандартные потоки к консоли,
// к которой только что прикрепился процесс. Хэндлы нужно открыть заново
// (CONIN$/CONOUT$) и пересоздать os.Std*, иначе bubbletea будет писать
// в недействительные хэндлы, захваченные при старте GUI-процесса.
func redirectStdHandles() {
	open := func(name string, access uintptr) uintptr {
		p, err := windows.UTF16PtrFromString(name)
		if err != nil {
			return 0
		}
		var h uintptr
		createFileW.Call(uintptr(unsafe.Pointer(p)), access,
			syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, 0,
			syscall.OPEN_EXISTING, 0, uintptr(unsafe.Pointer(&h)))
		return h
	}

	if h := open("CONIN$", windows.GENERIC_READ); h != 0 {
		setStdHandle.Call(stdInput, h)
		os.Stdin = os.NewFile(h, "CONIN$")
	}
	if h := open("CONOUT$", windows.GENERIC_READ|windows.GENERIC_WRITE); h != 0 {
		setStdHandle.Call(stdOutput, h)
		setStdHandle.Call(stdError, h)
		os.Stdout = os.NewFile(h, "CONOUT$")
		os.Stderr = os.NewFile(h, "CONOUT$")
	}
}

// HideConsoleIfOwned — больше не нужен: консоль никогда не выделяется
// самим процессом (она либо родительская, либо вкладка Windows Terminal).
func HideConsoleIfOwned() {}

// HideConsole — no-op по той же причине: у GUI-процесса нет своей консоли.
func HideConsole() {}

// EnsureTUIConsole готовит окружение для TUI. Если процесс запущен из
// терминала — TUI работает в его консоли. Если консоли нет (двойной клик,
// ярлык, автозапуск «С окном») — интерфейс принудительно открывается в
// новой вкладке Windows Terminal, а текущий процесс завершается.
func EnsureTUIConsole() {
	if attachParentConsole() {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		showTerminalRequired(fmt.Errorf("не удалось определить путь к бинарнику: %w", err))
		os.Exit(1)
	}
	if launchTUIInTerminal(exe) {
		os.Exit(0)
	}
	showTerminalRequired(nil)
	os.Exit(1)
}

// OpenTUIWindow открывает TUI в новой вкладке Windows Terminal. Возвращает
// false, если поддерживаемый терминал не найден (ошибку в этом случае
// покажет EnsureTUIConsole при повторной попытке запуска TUI).
func OpenTUIWindow() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	return launchTUIInTerminal(exe)
}

// findWindowsTerminal ищет wt.exe везде, где он может оказаться:
// в PATH (scoop/choco/портативная установка) и в каталоге execution
// aliases пакетов из Microsoft Store (стабильная и preview-версии).
func findWindowsTerminal() (string, bool) {
	if p, err := exec.LookPath("wt.exe"); err == nil {
		return p, true
	}
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		apps := filepath.Join(local, "Microsoft", "WindowsApps")
		for _, c := range []string{
			filepath.Join(apps, "wt.exe"),
			filepath.Join(apps, "Microsoft.WindowsTerminal_8wekyb3d8bbwe", "wt.exe"),
		} {
			if _, err := os.Stat(c); err == nil {
				return c, true
			}
		}
		// На случай других версий пакета (preview, канареечная сборка).
		if entries, err := os.ReadDir(apps); err == nil {
			for _, e := range entries {
				if strings.HasPrefix(strings.ToLower(e.Name()), "microsoft.windowsterminal") {
					p := filepath.Join(apps, e.Name(), "wt.exe")
					if _, err := os.Stat(p); err == nil {
						return p, true
					}
				}
			}
		}
	}
	return "", false
}

// launchTUIInTerminal открывает вкладку Windows Terminal, внутри которой
// PowerShell запускает TUI. Обёртка из PowerShell обязательна: напрямую
// запущенный wt процесс консоль-наследник псевдоконсоль не получает,
// а через powershell TUI унаследует консоль вкладки (AttachConsole).
func launchTUIInTerminal(exe string) bool {
	wt, ok := findWindowsTerminal()
	if !ok {
		return false
	}
	ps := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	if _, err := os.Stat(ps); err != nil {
		ps = "powershell.exe"
	}
	quoted := strings.ReplaceAll(exe, "'", "''")
	inner := fmt.Sprintf("& '%s' tui", quoted)
	cmd := exec.Command(wt, "nt", "--title", "Fluffify",
		ps, "-NoProfile", "-Command", inner)
	if err := cmd.Start(); err != nil {
		return false
	}
	_ = cmd.Process.Release()
	return true
}

// showTerminalRequired показывает ошибку: поддерживаемый терминал не найден.
// GUI-приложение без консоли, поэтому — окно сообщения, а не stderr.
func showTerminalRequired(cause error) {
	text := "Для запуска интерфейса Fluffify требуется Windows Terminal.\n\n" +
		"Windows Terminal входит в состав Windows 11 и доступен в Microsoft Store для Windows 10.\n" +
		"Установите его и запустите Fluffify снова."
	if cause != nil {
		text += "\n\n" + cause.Error()
	}
	title := "Fluffify — терминал не найден"
	tptr, _ := windows.UTF16PtrFromString(title)
	mptr, _ := windows.UTF16PtrFromString(text)
	messageBox.Call(0, uintptr(unsafe.Pointer(mptr)), uintptr(unsafe.Pointer(tptr)),
		mbIconError|mbSystemModal|mbTopmost)
}
