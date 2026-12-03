//go:build !windows

package osutil

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
)

// extractXrayFromZip достаёт только бинарник ядра: геобазы и лицензии из
// релизного архива игнорируются (геобазы качает geo-провайдер).
func TestExtractXrayFromZip(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "core.zip")

	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for _, name := range []string{"geoip.dat", "README.md", "xray", "LICENSE"} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		content := []byte("binary-" + name)
		if name == "xray" {
			content = []byte("\x7fELF-fake-core")
		}
		if _, err := w.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	if err := extractXrayFromZip(zipPath, dir); err != nil {
		t.Fatalf("extractXrayFromZip: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(dir, "xray"))
	if err != nil {
		t.Fatalf("ядро не распаковано: %v", err)
	}
	if string(data) != "\x7fELF-fake-core" {
		t.Fatalf("содержимое ядра неверное: %q", data)
	}
	// Ядро должно быть исполняемым.
	info, err := os.Stat(filepath.Join(dir, "xray"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&0o111 == 0 {
		t.Fatalf("ядро не исполняемое: %v", info.Mode())
	}
	// Геобазы не распаковываем.
	if _, err := os.Stat(filepath.Join(dir, "geoip.dat")); err == nil {
		t.Fatal("геобаза из архива не должна попадать в каталог ядра")
	}
	// Временный архив должен быть удалён вызывающим кодом (downloadCore) —
	// здесь проверяем только отсутствие мусора от rename.
	if _, err := os.Stat(filepath.Join(dir, ".xray.tmp")); err == nil {
		t.Fatal("временный файл .xray.tmp не переименован")
	}
}

// Архив без ядра — внятная ошибка.
func TestExtractXrayFromZipNoCore(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "core.zip")

	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, _ := zw.Create("README.md")
	if _, err := w.Write([]byte("nothing here")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	if err := extractXrayFromZip(zipPath, dir); err == nil {
		t.Fatal("ожидали ошибку про отсутствие xray в архиве")
	}
}

// progressReader дёргает коллбек не чаще раза в мегабайт.
func TestProgressReaderThrottle(t *testing.T) {
	calls := 0
	pr := &progressReader{r: zeroReader{}, total: 3 << 20, fn: func(done, total int64) {
		calls++
		if total != 3<<20 {
			t.Fatalf("total = %d", total)
		}
	}}
	buf := make([]byte, 1<<20)
	for i := 0; i < 3; i++ {
		if _, err := pr.Read(buf); err != nil {
			t.Fatal(err)
		}
	}
	// 3 МБ по 1 МБ: вызовы на 0..1 МБ (переход -1→0), 1→2, 2→3... фактическое
	// число вызовов зависит от границ — важно лишь, что не больше числа мегабайт+1.
	if calls > 4 {
		t.Fatalf("слишком много вызовов коллбека: %d", calls)
	}
	if calls == 0 {
		t.Fatal("коллбек не вызывался ни разу")
	}
}

type zeroReader struct{}

func (zeroReader) Read(b []byte) (int, error) {
	for i := range b {
		b[i] = 0
	}
	return len(b), nil
}
