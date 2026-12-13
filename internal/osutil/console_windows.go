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

var getConsoleWindow = user32DLL.NewProc("GetConsoleWindow")

var attachConsole = windows.NewLazySystemDLL("kernel32.dll").NewProc("AttachConsole")

var allocConsole = windows.NewLazySystemDLL("kernel32.dll").NewProc("AllocConsole")

var getStdHandle = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetStdHandle")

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

	// childEnvMarker — маркер дочернего запуска в терминале: страховка от
	// бесконечного каскада вкладок, если консоль всё же не получена.
	childEnvMarker = "FLUFFIFY_TUI_CHILD=1"
)

// SetupConsoleFor готовит консоль под режим запуска. Основной бинарник собран
// с GUI-подсистемой: фоновые режимы и интерактивные консоль не создают вовсе —
// TUI сам решает, где жить (EnsureTUIConsole), а CLI-команды присоединяются к
// консоли терминала, откуда их запустили.
func SetupConsoleFor(cmd string) {
	switch cmd {
	case "tray", "daemon", "daemon-hidden", "open", "win", "tui":
		return
	default:
		attachParentConsole()
	}
}

// hasStdConsole сообщает, привязаны ли стандартные потоки к консоли.
// Для консольного tui-компаньона в Windows Terminal GetConsoleWindow пуст
// (псевдоконсоль без окна), но хэндлы stdout уже установлены — этого
// достаточно, чтобы работать в текущей вкладке.
func hasStdConsole() bool {
	if r, _, _ := getConsoleWindow.Call(); r != 0 {
		return true
	}
	if r, _, _ := getStdHandle.Call(stdOutput); r != 0 {
		return true
	}
	return false
}

// attachParentConsole присоединяет GUI-процесс к консоли родительского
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

// HideConsoleIfOwned — не нужен: консоль никогда не выделяется самим
// процессом фоновых режимов (GUI-подсистема).
func HideConsoleIfOwned() {}

// HideConsole — no-op по той же причине: у GUI-процесса нет своей консоли.
func HideConsole() {}

// EnsureTUIConsole готовит окружение для TUI:
//  1. консоль уже есть (tui-компаньон в Windows Terminal / запуск из
//     conhost) — работаем в ней;
//  2. процесс запущен из терминала — прицепляемся к консоли родителя;
//  3. консоли нет (двойной клик, ярлык, автозапуск «С окном») — открываем
//     новую вкладку Windows Terminal с tui-компаньоном и завершаемся;
//  4. терминала нет — сообщение о необходимости поддерживаемого терминала.
func EnsureTUIConsole() {
	if hasStdConsole() {
		return
	}
	if attachParentConsole() {
		return
	}
	if os.Getenv(childEnvMarker) != "" {
		// Уже внутри терминальной сессии, но консоль не досталась: чтобы не
		// плодить вкладки бесконечно, создаём отдельную консоль.
		allocConsoleFallback()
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
// false, если терминал не найден (ошибку покажет EnsureTUIConsole при
// повторной попытке запуска TUI).
func OpenTUIWindow() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	return launchTUIInTerminal(exe)
}

// locateCompanion возвращает путь к консольному tui-компаньону: сначала
// рядом с основным бинарником (Fluffify-tui.exe при Fluffify.exe), затем —
// распакованный из вшитого ресурса в каталог с ядром (%LocalAppData%\Fluffify\bin).
func locateCompanion(exe string) (string, error) {
	if c := companionTUI(exe); c != "" {
		return c, nil
	}
	return extractCompanion()
}

// extractCompanion распаковывает вшитый Fluffify-tui.exe туда же, где живёт
// ядро (%LocalAppData%\Fluffify\bin). Файл перезаписывается, только если
// отсутствует или изменился размер — обновление версии подхватывается так же,
// как ядро.
func extractCompanion() (string, error) {
	if len(tuiCompanion) == 0 {
		return "", fmt.Errorf("tui-компаньон не вшит в бинарник")
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(cache, "Fluffify", "bin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "Fluffify-tui.exe")
	if info, err := os.Stat(path); err != nil || int64(len(tuiCompanion)) != info.Size() {
		tmp := filepath.Join(dir, ".Fluffify-tui.tmp")
		if err := os.WriteFile(tmp, tuiCompanion, 0o755); err != nil {
			return "", err
		}
		if err := os.Rename(tmp, path); err != nil {
			_ = os.Remove(tmp)
			return "", err
		}
	}
	return path, nil
}

// companionTUI возвращает путь к консольному tui-компаньону рядом с
// основным бинарником (Fluffify-tui.exe при Fluffify.exe). Компаньон собран
// с консольной подсистемой и внутри вкладки Windows Terminal гарантированно
// получает псевдоконсоль, в отличие от GUI-процесса.
func companionTUI(exe string) string {
	base := strings.TrimSuffix(filepath.Base(exe), ".exe")
	if base == "" {
		return ""
	}
	companion := filepath.Join(filepath.Dir(exe), base+"-tui.exe")
	if st, err := os.Stat(companion); err == nil && !st.IsDir() {
		return companion
	}
	return ""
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

// launchTUIInTerminal открывает вкладку Windows Terminal с TUI. Компаньон
// с консольной подсистемой запускается напрямую — консольный процесс внутри
// вкладки получает псевдоконсоль от самого терминала. Если компаньона нет,
// используется powershell-обёртка основного бинарника.
func launchTUIInTerminal(exe string) bool {
	wt, ok := findWindowsTerminal()
	if !ok {
		return false
	}
	companion, err := locateCompanion(exe)
	if err != nil {
		return false
	}
	child := os.Environ()
	child = append(child, childEnvMarker, "FLUFFIFY_MAIN="+exe)
	cmd := exec.Command(wt, "nt", "--title", "Fluffify", companion, "tui")
	cmd.Env = child
	if err := cmd.Start(); err != nil {
		return false
	}
	_ = cmd.Process.Release()
	return true
}

// allocConsoleFallback выделяет отдельную консоль — последний рубеж для
// нестандартных окружений, когда ни родительская консоль, ни вкладка
// Windows Terminal недоступны.
func allocConsoleFallback() {
	if r, _, _ := allocConsole.Call(); r == 0 {
		return
	}
	redirectStdHandles()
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
