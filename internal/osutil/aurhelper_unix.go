//go:build !windows

package osutil

import (
	"os/exec"
	"path/filepath"
)

// aurHelpers — AUR-хелперы в порядке предпочтения. Все pacman-совместимые:
// понимают «-S --needed --noconfirm xray».
var aurHelpers = []string{"yay", "paru", "pikaur", "trizen", "pakku"}

// AURHelper возвращает первый доступный AUR-хелпер (yay/paru/...) или "",
// если в системе нет ни одного.
func AURHelper() string {
	for _, h := range aurHelpers {
		if _, err := exec.LookPath(h); err == nil {
			return h
		}
	}
	return ""
}

// CorePath — абсолютный путь к ядру или "", если xray нигде нет
// (PATH, папка рядом с приложением, юзер-каталог). Ничего не скачивает —
// для проверки перед выбором способа установки ядра.
func CorePath() string {
	if p := ResolveBinary("xray"); filepath.IsAbs(p) {
		return p
	}
	return ""
}
