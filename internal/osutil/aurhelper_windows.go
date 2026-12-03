//go:build windows

package osutil

import "os"

// CorePath — путь к извлечённому ядру, если оно уже на месте, иначе "".
// На Windows ядро встроено в exe и распаковывается при запуске.
func CorePath() string {
	p := CoreBinPath()
	if p == "" {
		return ""
	}
	if st, err := os.Stat(p); err == nil && !st.IsDir() {
		return p
	}
	return ""
}

// AURHelper на Windows не существует (AUR — способ доставки ядра только
// на Arch-подобных системах).
func AURHelper() string { return "" }
