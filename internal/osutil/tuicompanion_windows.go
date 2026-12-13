//go:build windows && !noembedtui

package osutil

import _ "embed"

// tuiCompanion — вшитый консольный tui-компаньон (Fluffify-tui.exe,
// собирается с тегом noembedtui перед основной сборкой). Основной exe
// самодостаточен: компаньон распаковывается рядом с ядром при первом
// открытии интерфейса.
//
//go:embed assets/Fluffify-tui.exe
var tuiCompanion []byte
