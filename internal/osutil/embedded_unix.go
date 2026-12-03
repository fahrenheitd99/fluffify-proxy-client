//go:build !windows

package osutil

// CoreBinPath — путь ядра xray: системный пакет, portable-папка рядом
// с приложением или юзер-каталог (~/.local/share/fluffify/bin), куда
// приложение само скачивает релиз (EnsureCoreFiles). В Linux ядро в
// бинарник не встроено. Если ядро не найдено, вернётся голое имя "xray":
// runner покажет внятную ошибку.
func CoreBinPath() string {
	return ResolveBinary("xray")
}
