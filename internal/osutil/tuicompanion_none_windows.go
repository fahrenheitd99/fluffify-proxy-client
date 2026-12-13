//go:build windows && noembedtui

package osutil

// tuiCompanion пуст в сборке самого компаньона (тег noembedtui): он не
// должен носить внутри себя самого себя.
var tuiCompanion []byte
