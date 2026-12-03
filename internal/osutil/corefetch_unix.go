//go:build !windows

package osutil

import (
	"archive/zip"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"

	"xray-tui/internal/about"
)

// xrayReleaseURL — архив релиза Xray-core для текущей архитектуры.
// Имена файлов релиза: Xray-linux-64.zip (amd64), Xray-linux-arm64-v8a.zip.
func xrayReleaseURL() (string, error) {
	switch runtime.GOARCH {
	case "amd64":
		return fmt.Sprintf("https://github.com/XTLS/Xray-core/releases/download/v%s/Xray-linux-64.zip", about.XrayCoreVersion), nil
	case "arm64":
		return fmt.Sprintf("https://github.com/XTLS/Xray-core/releases/download/v%s/Xray-linux-arm64-v8a.zip", about.XrayCoreVersion), nil
	default:
		return "", fmt.Errorf("архитектура %s не поддерживается: поставь пакет xray из AUR", runtime.GOARCH)
	}
}

// EnsureCoreFiles подтягивает ядро xray, если его нет (тихо, без прогресса).
// Возвращает каталог с ядром ("", если используется системный пакет).
func EnsureCoreFiles() (string, error) {
	return EnsureCoreFilesProgress(nil)
}

// EnsureCoreFilesProgress подтягивает ядро xray, если его нет:
//
//  1. системный пакет (PATH) или ядро рядом с приложением — ничего не качаем;
//  2. скачанное ранее ядро в юзер-каталоге — проверяем маркер версии
//     (новая версия приложения тянет свежее ядро);
//  3. иначе релиз Xray-core скачивается с GitHub (тот же билд, что встроен
//     в Windows-сборку) и распаковывается в ~/.local/share/fluffify/bin.
//
// Возвращает каталог с ядром ("", если используется системный пакет).
func EnsureCoreFilesProgress(progress ProgressFn) (string, error) {
	path := ResolveBinary("xray")
	if filepath.IsAbs(path) {
		if filepath.Dir(path) != UserCoreDir() {
			return "", nil // системный пакет или portable-папка
		}
		if coreVersionMarker(path) == about.XrayCoreVersion {
			return filepath.Dir(path), nil // уже скачано, версия совпадает
		}
	}

	dir := UserCoreDir()
	if dir == "" {
		return "", fmt.Errorf("не удалось определить каталог данных пользователя")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return downloadCore(progress, dir)
}

// downloadCore скачивает релиз Xray-core и распаковывает ядро в dir.
// Запись атомарная: временный файл + rename, параллельные процессы безопасны.
func downloadCore(progress ProgressFn, dir string) (string, error) {
	url, err := xrayReleaseURL()
	if err != nil {
		return "", err
	}

	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "fluffify/"+about.XrayCoreVersion)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("не удалось скачать %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("не удалось скачать %s: HTTP %d", url, resp.StatusCode)
	}

	tmp, err := os.CreateTemp(dir, "xray-core-*.zip")
	if err != nil {
		return "", err
	}
	zipPath := tmp.Name()
	defer func() { _ = os.Remove(zipPath) }()

	var pr io.Reader = resp.Body
	if progress != nil {
		pr = &progressReader{r: resp.Body, total: resp.ContentLength, fn: progress}
	}
	if _, err := io.Copy(tmp, pr); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("скачивание прервано: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}

	if err := extractXrayFromZip(zipPath, dir); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, "version"), []byte(about.XrayCoreVersion), 0o644); err != nil {
		return "", err
	}
	return dir, nil
}

// extractXrayFromZip достаёт файл ядра "xray" из релизного архива Xray-core
// (в архиве также geoip.dat/geosite.dat и лицензии — геобазы клиент качает
// отдельно, см. internal/geo).
func extractXrayFromZip(zipPath, dir string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("не удалось открыть архив ядра: %w", err)
	}
	defer zr.Close()

	for _, f := range zr.File {
		if f.Name != "xray" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		data, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			return err
		}
		tmp := filepath.Join(dir, ".xray.tmp")
		if err := os.WriteFile(tmp, data, 0o755); err != nil {
			return err
		}
		return os.Rename(tmp, filepath.Join(dir, "xray"))
	}
	return fmt.Errorf("в архиве нет файла xray")
}

// coreVersionMarker читает маркер версии скачанного ядра (файл "version"
// рядом с бинарником); "" — маркера нет.
func coreVersionMarker(binPath string) string {
	data, err := os.ReadFile(filepath.Join(filepath.Dir(binPath), "version"))
	if err != nil {
		return ""
	}
	return string(data)
}

// progressReader считает байты и раз в мегабайт дёргает коллбек.
type progressReader struct {
	r      io.Reader
	n      int64
	total  int64
	fn     ProgressFn
	lastMB int64
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 {
		p.n += int64(n)
		if p.fn != nil && p.n>>20 != p.lastMB {
			p.lastMB = p.n >> 20
			p.fn(p.n, p.total)
		}
	}
	return n, err
}
