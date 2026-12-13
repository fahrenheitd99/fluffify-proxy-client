//go:build !windows

package osutil

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

// OpenInEditor открывает файл во внешнем системном редакторе так, чтобы
// вызывающий TUI не замер и не был связан с процессом редактора:
// редактор стартует detached (новая сессия), ожидание завершения живёт
// в фоновой горутине — зомби-процессы не накапливаются, сигналы TUI не
// затрагивают.
//
// Linux: сначала xdg-open (GUI-редактор по ассоциации файлов); если его
// нет — $EDITOR (может быть консольным, тогда запускайте TUI из терминала).
func OpenInEditor(path string) error {
	var cmd *exec.Cmd
	if _, err := exec.LookPath("xdg-open"); err == nil {
		cmd = exec.Command("xdg-open", path)
	} else if editor := strings.TrimSpace(os.Getenv("EDITOR")); editor != "" {
		cmd = exec.Command("sh", "-c", editor+" "+shellQuote(path))
	} else {
		return errors.New("не найден xdg-open и не задан $EDITOR")
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// shellQuote — экранирование одного аргумента для sh -c.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}
