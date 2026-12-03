//go:build !windows

package daemon

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"time"

	"xray-tui/internal/autostart"
	"xray-tui/internal/ipc"
	"xray-tui/internal/osutil"
)

// EnsureTUNReady приводит демона в состояние, пригодное для TUN:
//
//  1. если пакетного system-юнита нет и у ядра нет файловых кап —
//     устанавливаем юнит через pkexec (один запрос пароля);
//  2. перезапускаем демона через юнит (ядро xray наследует
//     CAP_NET_ADMIN из ambient-кап) или обычного — если права уже
//     у самого ядра.
//
// Возвращает nil, когда работающий демон готов запустить TUN.
func EnsureTUNReady(ctx context.Context, socketPath string) error {
	client := ipc.NewClient(socketPath)
	st, statErr := client.Status()
	if statErr == nil && st.TunReady {
		return nil
	}

	unitOK := autostart.SystemDaemonUnitAvailable()
	capsOK := osutil.XrayFileCaps("")
	if !unitOK && !capsOK {
		if err := autostart.InstallSystemDaemonUnit(); err != nil {
			return err
		}
		unitOK = true
	}

	if statErr == nil {
		// Демон жив, но прав на TUN нет: перезапускаем его с правами.
		// Quit останавливает и ядро, так что «висящих» TUN-интерфейсов не
		// останется.
		_ = client.Quit()
		waitDaemonDown(client, 5*time.Second)
	}

	if unitOK {
		if !autostart.Start() {
			return fmt.Errorf("демон fluffify-daemon@<user> не запустился — проверь, что твой пользователь в группе wheel")
		}
	} else {
		// Файловые капы уже у ядра: хватит обычного демона без юнита.
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		cmd := exec.Command(exe, "daemon")
		osutil.Detach(cmd)
		devNull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
		if err == nil {
			defer devNull.Close()
			cmd.Stdout = devNull
			cmd.Stderr = devNull
		}
		if err := cmd.Start(); err != nil {
			return fmt.Errorf("не удалось запустить демона: %w", err)
		}
	}

	if !waitDaemonReady(ctx, client, 10*time.Second) {
		return fmt.Errorf("демон не отвечает после перезапуска")
	}
	fresh, err := client.Status()
	if err != nil {
		return err
	}
	if !fresh.TunReady {
		return fmt.Errorf("демон запущен, но прав на TUN по-прежнему недостаточно")
	}
	return nil
}

// waitDaemonReady ждёт, пока демон поднимет IPC-сокет (права не проверяем:
// на Linux демон из юнита не root и Elevated у него false).
func waitDaemonReady(ctx context.Context, client *ipc.Client, timeout time.Duration) bool {
	deadline := time.After(timeout)
	for {
		select {
		case <-ctx.Done():
			return false
		case <-deadline:
			return false
		default:
		}
		if _, err := client.Status(); err == nil {
			return true
		}
		time.Sleep(150 * time.Millisecond)
	}
}
