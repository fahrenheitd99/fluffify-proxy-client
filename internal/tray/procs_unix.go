//go:build !windows

package tray

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"xray-tui/internal/osutil"
)

// killNames — имена образов, которые «Выйти» гасит целиком: приложение
// (Fluffify и старое имя xray-tui) и ядро Xray. Демоны при SIGTERM
// завершаются чисто и сами гасят своё ядро; прямой SIGTERM ядру — страховка
// для сирот после жёстких убийств.
var killNames = map[string]bool{
	"fluffify":      true, "fluffify.exe": true,
	"xray-tui":      true, "xray-tui.exe": true,
	"xray":          true, "xray.exe":     true,
}

// terminateSiblingProcs завершает остальные процессы Fluffify (демон,
// окна TUI) и ядро Xray.
func terminateSiblingProcs() {
	myPID := os.Getpid()
	exe, _ := os.Executable()
	selfBase := filepath.Base(exe)
	if selfBase == "" || selfBase == "." {
		selfBase = osutil.SelfName()
	}

	entries, err := os.ReadDir("/proc")
	if err != nil {
		return
	}

	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 1 || pid == myPID {
			continue
		}

		matched := false
		if target, err := os.Readlink(filepath.Join("/proc", e.Name(), "exe")); err == nil {
			clean := strings.TrimSuffix(target, " (deleted)")
			base := filepath.Base(clean)
			if (exe != "" && clean == exe) || base == selfBase || killNames[base] {
				matched = true
			}
		}
		if !matched {
			if raw, err := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline")); err == nil && len(raw) > 0 {
				parts := strings.Split(string(raw), "\x00")
				if len(parts) > 0 {
					base := filepath.Base(parts[0])
					if base == selfBase || killNames[base] {
						matched = true
					}
				}
			}
		}

		if matched {
			_ = syscall.Kill(pid, syscall.SIGTERM)
		}
	}
}
