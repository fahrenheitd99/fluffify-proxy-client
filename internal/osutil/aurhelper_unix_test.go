//go:build !windows

package osutil

import (
	"os"
	"path/filepath"
	"testing"
)

// fakeBins создаёт каталог с фейковыми исполняемыми и возвращает путь к нему.
func fakeBins(t *testing.T, names ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, n := range names {
		p := filepath.Join(dir, n)
		if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestCorePathFindsBinaryInPATH(t *testing.T) {
	bins := fakeBins(t, "xray")
	t.Setenv("PATH", bins)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", "")
	if got := CorePath(); got != filepath.Join(bins, "xray") {
		t.Fatalf("CorePath() = %q, want %q", got, filepath.Join(bins, "xray"))
	}
}

func TestCorePathEmptyWithoutBinary(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", "")
	if got := CorePath(); got != "" {
		t.Fatalf("CorePath() = %q, want \"\"", got)
	}
}

func TestAURHelperEmptyWithoutHelpers(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if got := AURHelper(); got != "" {
		t.Fatalf("AURHelper() = %q, want \"\"", got)
	}
}

func TestAURHelperPrefersKnownHelpers(t *testing.T) {
	// Только paru и pakku — должен выбрать paru (раньше в списке).
	bins := fakeBins(t, "paru", "pakku")
	t.Setenv("PATH", bins)
	if got := AURHelper(); got != "paru" {
		t.Fatalf("AURHelper() = %q, want paru", got)
	}
}
