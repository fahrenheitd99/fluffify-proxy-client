//go:build windows

package tray

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"xray-tui/internal/osutil"
)

// terminateSiblingProcs завершает процессы приложения (Fluffify и старое
// имя xray-tui) и ядро Xray: «Выйти» должен гасить всё. Первый проход —
// обычный taskkill (своих процессов он не боится). Повышенные процессы
// (демон/ядро, запущенные от администратора для TUN) обычному taskkill
// недоступны: если после первого прохода что-то осталось, повторяем с
// запросом UAC (Start-Process -Verb RunAs); отказ пользователя в UAC —
// процессы остаются, это неотменимое право Windows.
func terminateSiblingProcs() {
	self := os.Getpid()
	selfName := selfImageName()
	images := append([]string{"xray.exe", "xray-tui.exe"}, selfName)

	for _, image := range images {
		args := []string{"/F", "/IM", image}
		if image == selfName {
			args = append(args, "/FI", "PID ne "+strconv.Itoa(self))
		}
		kill := exec.Command("taskkill", args...)
		osutil.HideChildConsole(kill)
		_ = kill.Run()
	}

	// Вторая волна: только то, что реально осталось живым (в т.ч.
	// повышенное), — гасим с elevation.
	for _, image := range images {
		for _, pid := range imagePIDs(image) {
			if image == selfName && pid == self {
				continue
			}
			script := "Start-Process taskkill -ArgumentList '/F','/PID','" +
				strconv.Itoa(pid) + "' -Verb RunAs -Wait"
			elevated := exec.Command("powershell", "-NoProfile", "-NonInteractive",
				"-Command", script)
			osutil.HideChildConsole(elevated)
			_ = elevated.Run()
		}
	}
}

// selfImageName — имя образа текущего процесса (Fluffify.exe / xray-tui.exe).
func selfImageName() string {
	if exe, err := os.Executable(); err == nil {
		if base := filepath.Base(exe); base != "" && base != "." {
			return base
		}
	}
	return osutil.SelfName()
}

// imagePIDs возвращает PID всех живых процессов с данным именем образа
// (tasklist в формате CSV); пусто — процесса нет или запросить не удалось.
func imagePIDs(image string) []int {
	cmd := exec.Command("tasklist", "/FI", "IMAGENAME eq "+image,
		"/FO", "CSV", "/NH")
	osutil.HideChildConsole(cmd)
	out, err := cmd.Output()
	if err != nil && len(out) == 0 {
		return nil
	}
	var pids []int
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Split(line, "\",\"")
		if len(fields) < 2 {
			continue
		}
		pid, err := strconv.Atoi(strings.Trim(fields[1], "\" "))
		if err == nil {
			pids = append(pids, pid)
		}
	}
	return pids
}
