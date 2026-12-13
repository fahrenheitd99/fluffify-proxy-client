//go:build !windows

package tray

// buildTrayIcons рендерит символическую SVG в PNG трёх состояний.
// Цвет «включено» — цвет системных иконок трея KDE (текст панели),
// «выключено» — тот же цвет с половинной непрозрачностью: на панели
// выглядит серым того же тона, как disabled-иконки KDE.
func buildTrayIcons(_ string) (offPNG, onPNG, errPNG []byte) {
	svgRaw := loadSymbolicSVG()
	systemIcon := trayIconColor()

	if b := renderSVGToPNG(colorizeSVG(svgRaw, systemIcon, 1.0)); len(b) > 0 {
		onPNG = b
	} else {
		onPNG = makeFallbackIconPNG("on")
	}

	if b := renderSVGToPNG(colorizeSVG(svgRaw, systemIcon, 0.5)); len(b) > 0 {
		offPNG = b
	} else {
		offPNG = makeFallbackIconPNG("off")
	}

	if b := renderSVGToPNG(colorizeSVG(svgRaw, errorIconColor, 1.0)); len(b) > 0 {
		errPNG = b
	} else {
		errPNG = makeFallbackIconPNG("err")
	}

	return offPNG, onPNG, errPNG
}
