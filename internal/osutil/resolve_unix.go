//go:build !windows

package osutil

import (
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
)

// UserCoreDir — каталог, куда приложение скачивает ядро, если системного
// пакета xray нет (в официальных репозиториях Arch его нет — только AUR).
// Симметрично Windows: там ядро живёт в %LocalAppData%\Fluffify\bin.
func UserCoreDir() string {
	base := os.Getenv("XDG_DATA_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			// В юнит-демоне $HOME может отсутствовать — берём из passwd.
			if u, err := user.Current(); err == nil {
				home = u.HomeDir
			}
		}
		if home == "" {
			return ""
		}
		base = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(base, "fluffify", "bin")
}

// ResolveBinary ищет ядро:
//
//  1. PATH — системный пакет (Arch: xray из AUR в /usr/bin; setcap и права
//     привязаны к этому файлу);
//  2. рядом с приложением — portable-установка «всё в одной папке»;
//  3. юзер-каталог данных — ядро, скачанное приложением (EnsureCoreFiles).
//
// Если ядро нигде не найдено, возвращается голое имя: runner покажет
// внятную ошибку «не найден xray».
func ResolveBinary(base string) string {
	name := ExeName(base)
	if path, err := exec.LookPath(name); err == nil {
		return path
	}
	if exe, err := os.Executable(); err == nil {
		candidate := filepath.Join(filepath.Dir(exe), name)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	if dir := UserCoreDir(); dir != "" {
		candidate := filepath.Join(dir, name)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	return name
}
