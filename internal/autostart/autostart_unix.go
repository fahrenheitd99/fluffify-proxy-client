//go:build !windows

package autostart

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	// unitName — user-юнит демона (без прав, прокси-режим; TUN через setcap).
	unitName = "xray-tui.service"

	// systemUnitPath — пакетный system-юнит fluffify-daemon@<user>: демон
	// работает от имени пользователя с минимальным набором кап
	// (CAP_NET_ADMIN, CAP_NET_RAW). TUN и перехват DNS работают без паролей
	// и без setcap; управление юнитом разрешено polkit-правилом пакета
	// (packaging/50-fluffify-daemon.rules).
	systemUnitPath = "/usr/lib/systemd/system/fluffify-daemon@.service"
)

// SystemDaemonUnitAvailable сообщает, установлен ли пакетный system-юнит
// демона. Если да — демон поднимается через него, а user-юнит гасится:
// иначе оба демона боролись бы за один IPC-сокет.
func SystemDaemonUnitAvailable() bool {
	if _, err := os.Stat(systemUnitPath); err != nil {
		return false
	}
	_, err := exec.LookPath("systemctl")
	return err == nil
}

// currentUserUID — числовой UID для экземпляра fluffify-daemon@<uid>.
// Инстанс — именно UID, а не логин: юнит ставит XDG_RUNTIME_DIR=/run/user/%i,
// а logind создаёт каталог по числовому UID; инстанс с логином дал бы
// несуществующий /run/user/<логин> и рестарт-луп демона.
func currentUserUID() string {
	if u, err := user.Current(); err == nil && u.Uid != "" {
		return u.Uid
	}
	return fmt.Sprint(os.Getuid())
}

// systemUnitInstance — имя экземпляра шаблонного system-юнита.
func systemUnitInstance() string {
	return "fluffify-daemon@" + currentUserUID() + ".service"
}

// SystemUnitInstance — публичное имя экземпляра system-юнита текущего
// пользователя (fluffify-daemon@<uid>.service) — для журналов и
// systemctl-команд в UI.
func SystemUnitInstance() string {
	return systemUnitInstance()
}

// SystemDaemonHasCaps проверяет, что активный экземпляр system-юнита
// реально имеет CAP_NET_ADMIN: MainPID юнита → /proc/<pid>/status.
// IPC-поле tun_ready появляется только в новых версиях демона, а капы —
// источник истины для прав TUN независимо от версии.
func SystemDaemonHasCaps() bool {
	if !SystemDaemonUnitAvailable() {
		return false
	}
	out, err := exec.Command("systemctl", "show", "-p", "MainPID", "--value", systemUnitInstance()).Output()
	if err != nil {
		return false
	}
	pid := strings.TrimSpace(string(out))
	if pid == "" || pid == "0" {
		return false
	}
	data, err := os.ReadFile("/proc/" + pid + "/status")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(data), "\n") {
		if v, ok := strings.CutPrefix(line, "CapEff:"); ok {
			mask, err := strconv.ParseUint(strings.TrimSpace(v), 16, 64)
			return err == nil && mask&(1<<12) != 0 // CAP_NET_ADMIN = 12
		}
	}
	return false
}

// Enabled сообщает, обеспечен ли автозапуск демона. С system-юнитом демон
// поднимается по требованию без пароля, так что автозапуск считается
// обеспеченным всегда.
func Enabled() bool {
	if SystemDaemonUnitAvailable() {
		return true
	}
	return exec.Command("systemctl", "--user", "is-enabled", "--quiet", unitName).Run() == nil
}

// SupportsModes — на Unix режимы те же, что в Windows: Выкл/В трее/С окном,
// через XDG autostart (~/.config/autostart/fluffify.desktop).
func SupportsModes() bool { return true }

// xdgAutostartPath — путь к autostart-файлу (~/.config/autostart или
// $XDG_CONFIG_HOME/autostart).
func xdgAutostartPath() (string, error) {
	cfg, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cfg, "autostart", "fluffify.desktop"), nil
}

// Mode — текущий режим автозапуска: "" (выкл), "tray" или "open" —
// по суффиксу Exec= в XDG autostart-файле.
func Mode() string {
	path, err := xdgAutostartPath()
	if err != nil {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "Exec="); ok {
			switch {
			case strings.HasSuffix(v, " tray"):
				return "tray"
			case strings.HasSuffix(v, " open"):
				return "open"
			}
		}
	}
	return ""
}

// SetMode устанавливает режим автозапуска: "" удаляет autostart-файл,
// "tray"/"open" записывает его с соответствующим аргументом.
func SetMode(mode string) error {
	path, err := xdgAutostartPath()
	if err != nil {
		return err
	}
	if mode == "" {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	if mode != "tray" && mode != "open" {
		return fmt.Errorf("неизвестный режим автозапуска: %s", mode)
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	content := fmt.Sprintf(`[Desktop Entry]
Type=Application
Name=Fluffify
Comment=Fluffify при входе в систему
Exec=%s %s
X-GNOME-Autostart-enabled=true
`, quoteExec(exe), mode)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content), 0o644)
}

// quoteExec экранирует путь для поля Exec по спецификации desktop-файлов:
// без спецсимволов — как есть, иначе — в двойных кавычках.
func quoteExec(exe string) string {
	if !strings.ContainsAny(exe, " \t\"\\") {
		return exe
	}
	return "\"" + strings.NewReplacer("\\", "\\\\", "\"", "\\\"").Replace(exe) + "\""
}

// Set — legacy-включение автозапуска демона (user-юнит) для установок без
// пакетного system-юнита. Настройки интерфейса используют SetMode.

// Set включает или выключает автозапуск демона при входе в систему.
// С system-юнитом управление автозапуском не требуется (демон стартует по
// требованию из приложения без пароля) — обе операции no-op.
func Set(enable bool) error {
	if SystemDaemonUnitAvailable() {
		return nil
	}

	if _, err := exec.LookPath("systemctl"); err != nil {
		return fmt.Errorf("systemctl не найден")
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	unitDir := filepath.Join(home, ".config", "systemd", "user")
	unitPath := filepath.Join(unitDir, unitName)

	if enable {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}

		// Юнит мог остаться от другой сборки (например, из старого каталога
		// проекта) или от старой версии с неработающими AmbientCapabilities:
		// тогда systemd поднимал бы устаревшего демона или падал с
		// 218/CAPABILITIES. Перезаписываем в обоих случаях.
		current, readErr := os.ReadFile(unitPath)
		if readErr != nil || !unitMatchesExe(string(current), exe) ||
			strings.Contains(string(current), "AmbientCapabilities") {
			if err := os.MkdirAll(unitDir, 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(unitPath, []byte(unitContent(exe)), 0o644); err != nil {
				return err
			}
		}
		_ = exec.Command("systemctl", "--user", "daemon-reload").Run()
		if out, err := exec.Command("systemctl", "--user", "enable", unitName).CombinedOutput(); err != nil {
			return fmt.Errorf("%s", strings.TrimSpace(string(out)))
		}
		return nil
	}

	if out, err := exec.Command("systemctl", "--user", "disable", unitName).CombinedOutput(); err != nil {
		return fmt.Errorf("%s", strings.TrimSpace(string(out)))
	}
	return nil
}

// unitContent — текст user-юнита, запускающего демон из указанного бинарника.
// Без AmbientCapabilities: user-менеджер systemd не владеет CAP_NET_ADMIN,
// юнит с такими правами не запускается вовсе (218/CAPABILITIES). Права на
// TUN выдаёт tun-setup: setcap на бинарнике ядра xray.
func unitContent(exe string) string {
	return fmt.Sprintf(`[Unit]
Description=Xray TUI Background Daemon
After=network-online.target

[Service]
Type=simple
ExecStart=%s daemon
Restart=on-failure
RestartSec=2

[Install]
WantedBy=default.target
`, exe)
}

// unitMatchesExe проверяет, что юнит запускает именно этот бинарник.
func unitMatchesExe(content, exe string) bool {
	return strings.Contains(content, "ExecStart="+exe+" ")
}

// systemDaemonUnitContent — текст system-юнита для установок без пакета
// (ExecStart указывает на текущий бинарник). Пакетный вариант —
// packaging/fluffify-daemon@.service; семантика та же: минимальный набор
// кап с наследованием в child-процесс ядра xray.
func systemDaemonUnitContent(exe string) string {
	return fmt.Sprintf(`[Unit]
Description=Fluffify xray-core daemon (%%i)
After=network-online.target
Wants=network-online.target

[Service]
# Экземпляр юнита — числовой UID пользователя (fluffify-daemon@1000):
# User= принимает и UID, а XDG_RUNTIME_DIR=/run/user/%%i тогда совпадает
# с каталогом, который logind создаёт при входе.
Type=simple
User=%%i
# Точный минимум прав: TUN-интерфейс (CAP_NET_ADMIN) и raw-сокеты для
# ICMP-пинга (CAP_NET_RAW). Ядро xray запускается child-процессом и
# наследует эти capabilities; setcap на бинарнике ядра не нужен.
AmbientCapabilities=CAP_NET_ADMIN CAP_NET_RAW
CapabilityBoundingSet=CAP_NET_ADMIN CAP_NET_RAW
NoNewPrivileges=yes
# Сокет IPC живёт в $XDG_RUNTIME_DIR/xray-tui/daemon.sock — тот же путь,
# что ищут TUI/трей юзера.
Environment=XDG_RUNTIME_DIR=/run/user/%%i
ExecStart=%s daemon
Restart=on-failure
RestartSec=3
`, exe)
}

// polkitRule — то же правило, что пакет кладёт в
// /usr/share/polkit-1/rules.d/50-fluffify-daemon.rules (packaging/):
// управление юнитом fluffify-daemon@* без пароля для wheel в активной
// сессии + четыре действия resolve1 для перехвата DNS.
const polkitRule = `polkit.addRule(function(action, subject) {
    if (!subject.local || !subject.active || !subject.isInGroup("wheel")) {
        return;
    }

    if (action.id === "org.freedesktop.systemd1.manage-units" &&
        (action.lookup("unit") || "").startsWith("fluffify-daemon@")) {
        return polkit.Result.YES;
    }

    switch (action.id) {
        case "org.freedesktop.resolve1.set-dns-servers":
        case "org.freedesktop.resolve1.set-domains":
        case "org.freedesktop.resolve1.set-default-route":
        case "org.freedesktop.resolve1.revert":
            return polkit.Result.YES;
    }
});`

// installScript — тело скрипта, выполняемого pkexec: system-юнит (если
// пакетного нет — юнит в /etc перекрыл бы его после установки пакета),
// polkit-правило и перечитывание юнитов.
const installScript = `set -e
if [ ! -f /usr/lib/systemd/system/fluffify-daemon@.service ]; then
  cat > /etc/systemd/system/fluffify-daemon@.service <<'FLUFFIFY_UNIT'
%s
FLUFFIFY_UNIT
fi
mkdir -p /etc/polkit-1/rules.d
cat > /etc/polkit-1/rules.d/50-fluffify-daemon.rules <<'FLUFFIFY_RULES'
%s
FLUFFIFY_RULES
systemctl daemon-reload
`

// InstallSystemDaemonUnit устанавливает system-юнит демона и polkit-правило
// через pkexec — один запрос пароля. Нужно установкам без пакета (go build,
// portable-папка): пакет кладёт оба файла сам. Пакетный юнит
// (/usr/lib/systemd/system) не перетирается.
func InstallSystemDaemonUnit() error {
	if _, err := exec.LookPath("pkexec"); err != nil {
		return fmt.Errorf("pkexec не найден — установи юнит и правило вручную (packaging/fluffify-daemon@.service)")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}

	script := fmt.Sprintf(installScript, systemDaemonUnitContent(exe), polkitRule)
	tmp, err := os.CreateTemp("", "fluffify-install-*.sh")
	if err != nil {
		return err
	}
	path := tmp.Name()
	defer func() { _ = os.Remove(path) }()
	if _, err := tmp.WriteString(script); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(path, 0o700); err != nil {
		return err
	}

	out, err := exec.Command("pkexec", "/bin/sh", path).CombinedOutput()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 126 {
			return fmt.Errorf("запрос прав отклонён (pkexec)")
		}
		msg := strings.SplitN(strings.TrimSpace(string(out)), "\n", 2)[0]
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("установка юнита не удалась: %s", msg)
	}
	return nil
}

// Start поднимает демон. С пакетным system-юнитом — через systemctl start
// (polkit-правило пакета снимает запрос пароля для wheel в активной сессии);
// /run/user/<uid> к этому моменту существует, поскольку вызов идёт из
// приложения после входа пользователя. Без пакета — через user-юнит.
// Перед стартом перечитываем юниты: пакет мог обновить юнит-файлы — без
// daemon-reload systemd продолжал бы рестарт-луп старого описания.
func Start() bool {
	if SystemDaemonUnitAvailable() {
		// Гасим мусор: инстансы старой схемы именования (@<логин> вместо
		// @<UID>) с рестарт-лупом и user-юнит, чей демон держал бы IPC-сокет
		// и мешал system-демону. Всё это — юзерские операции, пароль не нужен.
		_ = exec.Command("systemctl", "stop", "fluffify-daemon@*.service").Run()
		_ = exec.Command("systemctl", "reset-failed", "fluffify-daemon@*.service").Run()
		_ = exec.Command("systemctl", "--user", "disable", "--now", unitName).Run()
		return exec.Command("systemctl", "start", systemUnitInstance()).Run() == nil
	}

	_ = exec.Command("systemctl", "--user", "daemon-reload").Run()
	_ = exec.Command("systemctl", "--user", "reset-failed", unitName).Run()
	return exec.Command("systemctl", "--user", "start", unitName).Run() == nil
}

// Stop останавливает демона, чтобы systemd не перезапустил его после
// выхода из трея.
func Stop() {
	if SystemDaemonUnitAvailable() {
		_ = exec.Command("systemctl", "stop", systemUnitInstance()).Run()
		return
	}
	_ = exec.Command("systemctl", "--user", "stop", unitName).Run()
}
