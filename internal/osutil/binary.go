package osutil

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// SelfName — имя текущего исполняемого файла (Fluffify.exe в Windows-сборке).
func SelfName() string {
	if exe, err := os.Executable(); err == nil {
		if base := filepath.Base(exe); base != "" && base != "." {
			return base
		}
	}
	if runtime.GOOS == "windows" {
		return "Fluffify.exe"
	}
	return "xray-tui"
}

// MainExe возвращает путь к основному GUI-бинарнику. Спавны демона/трея и
// запись автозапуска всегда должны указывать на Fluffify.exe: текущим
// процессом может оказаться консольный tui-компаньон (Fluffify-tui.exe),
// а его спавны фоновых режимов создали бы видимые окна консоли.
func MainExe() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if runtime.GOOS != "windows" {
		return exe, nil
	}
	dir := filepath.Dir(exe)
	name := strings.TrimSuffix(filepath.Base(exe), ".exe")
	if strings.HasSuffix(name, "-tui") {
		candidate := filepath.Join(dir, strings.TrimSuffix(name, "-tui")+".exe")
		if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
			return candidate, nil
		}
	}
	return exe, nil
}
