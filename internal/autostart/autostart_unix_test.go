//go:build !windows

package autostart

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Юнит pkexec-установки должен совпадать по семантике с пакетным
// (packaging/fluffify-daemon@.service): те же капы, тот же ExecStart.
func TestSystemDaemonUnitContent(t *testing.T) {
	exe := "/opt/fluffify/bin/xray-tui"
	unit := systemDaemonUnitContent(exe)

	for _, want := range []string{
		"ExecStart=" + exe + " daemon",
		"User=%i",
		"AmbientCapabilities=CAP_NET_ADMIN CAP_NET_RAW",
		"CapabilityBoundingSet=CAP_NET_ADMIN CAP_NET_RAW",
		"NoNewPrivileges=yes",
		"Environment=XDG_RUNTIME_DIR=/run/user/%i",
		"Restart=on-failure",
	} {
		if !strings.Contains(unit, want) {
			t.Fatalf("в юните нет %q:\n%s", want, unit)
		}
	}
	// fmt.Sprintf не должен съесть спецификаторы systemd (%i).
	if strings.Contains(unit, "%!i") {
		t.Fatalf("юнит повреждён форматированием:\n%s", unit)
	}
}

// Скрипт установки обязан не трогать пакетный юнит: юнит в /etc перекрыл бы
// пакетный (/usr/lib) после обновления пакета.
func TestInstallScriptKeepsPackagedUnit(t *testing.T) {
	if !strings.Contains(installScript, "if [ ! -f /usr/lib/systemd/system/fluffify-daemon@.service ]") {
		t.Fatalf("скрипт перетирает пакетный юнит:\n%s", installScript)
	}
	if !strings.Contains(installScript, "systemctl daemon-reload") {
		t.Fatalf("скрипт не перечитывает юниты:\n%s", installScript)
	}
}

// polkit-правило pkexec-установки совпадает по смыслу с пакетным
// (packaging/50-fluffify-daemon.rules).
func TestPolkitRuleMatchesPackaged(t *testing.T) {
	pkg, err := os.ReadFile(filepath.Join("..", "..", "packaging", "50-fluffify-daemon.rules"))
	if err != nil {
		t.Fatalf("нет пакетного правила: %v", err)
	}
	for _, want := range []string{
		`startsWith("fluffify-daemon@")`,
		`isInGroup("wheel")`,
		"set-dns-servers",
		"set-domains",
		"set-default-route",
		"revert",
	} {
		if !strings.Contains(string(pkg), want) {
			t.Fatalf("в пакетном правиле нет %q", want)
		}
		if !strings.Contains(polkitRule, want) {
			t.Fatalf("в pkexec-правиле нет %q:\n%s", want, polkitRule)
		}
	}
}

// Экземпляр юнита — числовой UID: инстанс с логином дал бы
// XDG_RUNTIME_DIR=/run/user/<логин> (его logind не создаёт) и
// рестарт-луп демона «mkdir permission denied».
func TestSystemUnitInstanceUsesUID(t *testing.T) {
	inst := systemUnitInstance()
	if !strings.HasPrefix(inst, "fluffify-daemon@") || !strings.HasSuffix(inst, ".service") {
		t.Fatalf("формат имени: %q", inst)
	}
	uid := strings.TrimSuffix(strings.TrimPrefix(inst, "fluffify-daemon@"), ".service")
	for _, r := range uid {
		if r < '0' || r > '9' {
			t.Fatalf("инстанс должен быть числовым UID, получен %q", uid)
		}
	}
}
