//go:build windows

package daemon

import (
	"context"
	"errors"
)

// EnsureTUNReady на Windows не используется: права демона там даёт
// UAC-перезапуск (restart-admin), см. RestartElevated.
func EnsureTUNReady(context.Context, string) error {
	return errors.New("не используется в Windows")
}
