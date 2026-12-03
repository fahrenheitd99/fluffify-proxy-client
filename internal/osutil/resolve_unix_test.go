//go:build !windows

package osutil

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"xray-tui/internal/about"
)

// UserCoreDir уважает XDG_DATA_HOME.
func TestUserCoreDirXDG(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", "/tmp/test-data")
	if got := UserCoreDir(); got != filepath.Join("/tmp/test-data", "fluffify", "bin") {
		t.Fatalf("UserCoreDir = %q", got)
	}
}

// Без XDG_DATA_HOME берём ~/.local/share.
func TestUserCoreDirDefault(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("HOME", home)
	want := filepath.Join(home, ".local", "share", "fluffify", "bin")
	if got := UserCoreDir(); got != want {
		t.Fatalf("UserCoreDir = %q, ждали %q", got, want)
	}
}

// Порядок поиска: системный PATH побеждает юзер-каталог.
func TestResolveBinaryPATHFirst(t *testing.T) {
	binDir := t.TempDir()
	coreDir := filepath.Join(t.TempDir(), "fluffify", "bin")
	if err := os.MkdirAll(coreDir, 0o755); err != nil {
		t.Fatal(err)
	}

	pathCore := filepath.Join(binDir, "xray")
	userCore := filepath.Join(coreDir, "xray")
	for _, p := range []string{pathCore, userCore} {
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	t.Setenv("PATH", binDir)
	t.Setenv("XDG_DATA_HOME", filepath.Dir(filepath.Dir(coreDir)))

	if got := ResolveBinary("xray"); got != pathCore {
		t.Fatalf("ResolveBinary = %q, ждали PATH-путь %q", got, pathCore)
	}
}

// Юзер-каталог — последний резерв: PATH пуст, рядом с тестовым бинарем
// xray нет, значит ядро должно найтись в скачанном каталоге.
func TestResolveBinaryUserDir(t *testing.T) {
	coreDir := filepath.Join(t.TempDir(), "fluffify", "bin")
	if err := os.MkdirAll(coreDir, 0o755); err != nil {
		t.Fatal(err)
	}
	userCore := filepath.Join(coreDir, "xray")
	if err := os.WriteFile(userCore, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("PATH", t.TempDir())
	t.Setenv("XDG_DATA_HOME", filepath.Dir(filepath.Dir(coreDir)))

	if got := ResolveBinary("xray"); got != userCore {
		t.Fatalf("ResolveBinary = %q, ждали юзер-каталог %q", got, userCore)
	}
}

// Скачанное ядро с актуальным маркером версии не перекачивается.
func TestEnsureCoreFilesProgressKeepsFreshDownload(t *testing.T) {
	if _, err := exec.LookPath("xray"); err == nil {
		t.Skip("в системе есть пакетный xray — проверяется только сценарий скачивания")
	}
	coreDir := filepath.Join(t.TempDir(), "fluffify", "bin")
	if err := os.MkdirAll(coreDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(coreDir, "xray"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(coreDir, "version"), []byte(about.XrayCoreVersion), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Setenv("PATH", t.TempDir())
	t.Setenv("XDG_DATA_HOME", filepath.Dir(filepath.Dir(coreDir)))

	dir, err := EnsureCoreFilesProgress(nil)
	if err != nil {
		t.Fatalf("EnsureCoreFilesProgress: %v", err)
	}
	if dir != coreDir {
		t.Fatalf("dir = %q, ждали %q", dir, coreDir)
	}
}

// Устаревший маркер версии → ядро перекачивается (downloadCore в тесте не
// запускаем — проверяем только, что свежий маркер распознаётся, а пустой
// требует обновления: качание проверяется интеграционно).
func TestCoreVersionMarker(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "xray")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := coreVersionMarker(bin); got != "" {
		t.Fatalf("без маркера получили %q", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "version"), []byte(about.XrayCoreVersion), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := coreVersionMarker(bin); got != about.XrayCoreVersion {
		t.Fatalf("маркер = %q, ждали %q", got, about.XrayCoreVersion)
	}
}
