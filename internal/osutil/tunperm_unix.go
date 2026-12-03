//go:build !windows

package osutil

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// HasTunPermission сообщает, может ли текущий процесс открыть /dev/net/tun
// и настроить интерфейс: root либо эффективный CAP_NET_ADMIN.
func HasTunPermission() bool {
	if os.Geteuid() == 0 {
		return true
	}
	status, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(status), "\n") {
		if value, ok := strings.CutPrefix(line, "CapEff:"); ok {
			mask, err := strconv.ParseUint(strings.TrimSpace(value), 16, 64)
			if err != nil {
				return false
			}
			return mask&(1<<12) != 0 // CAP_NET_ADMIN = 12
		}
	}
	return false
}

var (
	capsMu     sync.Mutex
	capsCache  string
	capsResult bool
	capsExpiry time.Time
)

// XrayFileCaps проверяет файловые capabilities (setcap) на бинарнике ядра:
// с ними xray получает CAP_NET_ADMIN независимо от прав демона. Результат
// кэшируется на 30 секунд: getcap — внешний процесс, а статус демона
// запрашивается каждую секунду.
func XrayFileCaps(binPath string) bool {
	if !filepath.IsAbs(binPath) {
		binPath = ResolveBinary("xray")
	}
	if binPath == "" || !filepath.IsAbs(binPath) {
		return false
	}

	capsMu.Lock()
	defer capsMu.Unlock()
	if capsCache == binPath && time.Now().Before(capsExpiry) {
		return capsResult
	}
	result := false
	if getcap, err := exec.LookPath("getcap"); err == nil {
		if out, err := exec.Command(getcap, binPath).Output(); err == nil {
			result = strings.Contains(string(out), "cap_net_admin")
		}
	}
	capsCache = binPath
	capsResult = result
	capsExpiry = time.Now().Add(30 * time.Second)
	return result
}

// TUNStartupProblem сообщает, сможет ли ядро xray (child-процесс демона)
// создать TUN-интерфейс: "" — сможет, иначе текст с инструкцией.
//
// Капы нужны именно ядру, а не биту suid на демоне: демон с CAP_NET_ADMIN
// передаёт их child-процессу (наследование при старте из system-юнита с
// AmbientCapabilities или от root), либо у бинарника xray есть файловые
// капы (setcap). Права доступа к файлу (chmod 777) на TUN не влияют.
// coreInstallHint — подсказка, как приложение само поставит ядро: на Arch
// с AUR-хелпером — пакет из AUR (обновляется с системой), без него —
// скачивание релиза в юзер-каталог.
func coreInstallHint() string {
	if helper := AURHelper(); helper != "" {
		return fmt.Sprintf("запусти приложение — оно поставит пакет xray из AUR через %s", helper)
	}
	return fmt.Sprintf("запусти приложение — оно скачает ядро само в %s (или поставь пакет xray из AUR: yay -S xray)", UserCoreDir())
}

func TUNStartupProblem(binPath string) string {
	if HasTunPermission() || XrayFileCaps(binPath) {
		return ""
	}
	bin := binPath
	if !filepath.IsAbs(bin) {
		bin = ResolveBinary("xray")
	}
	if !filepath.IsAbs(bin) {
		return fmt.Sprintf("ядро xray не найдено: поставь пакет xray (в Arch он есть только в AUR) или %s", coreInstallHint())
	}
	return fmt.Sprintf(
		"TUN недоступен: у демона нет CAP_NET_ADMIN и на ядре (%s) нет файловых кап. "+
			"chmod 777 не помогает — нужны capabilities, а не права на файл. Одно из двух: "+
			"«%s tun-setup --install» (system-юнит с правами, один запрос пароля) "+
			"или «sudo setcap cap_net_admin,cap_net_raw+ep %s»",
		bin, SelfName(), bin)
}
