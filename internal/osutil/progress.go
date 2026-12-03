package osutil

// ProgressFn — прогресс подготовки ядра: готово и всего байт.
type ProgressFn func(done, total int64)
