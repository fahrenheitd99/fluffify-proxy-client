//go:build windows

package osutil

import (
	"os/exec"
	"syscall"
)

// OpenInEditor открывает файл ассоциированным приложением так, чтобы
// вызывающий TUI не замер и не был связан с редактором: cmd.exe /c start
// возвращается сразу, редактор живёт в отдельной процессной группе,
// ожидание его завершения — в фоновой горутине. Флаги (createNoWindow,
// createNewProcessGroup) объявлены в hide_windows.go / detach_windows.go.
func OpenInEditor(path string) error {
	cmd := exec.Command("cmd.exe", "/c", "start", "", path)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: createNoWindow | createNewProcessGroup,
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
