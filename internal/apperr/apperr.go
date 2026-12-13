// Package apperr — единое дерево ошибок приложения: домен → код → заголовок.
// Человекочитаемый текст не хранится в месте сбоя, а генерируется из
// центрального реестра шаблонов; формулировки обезличенные (констатация
// проблемы, без обращений к пользователю).
package apperr

import (
	"errors"
	"fmt"
)

// Severity — уровень записи; в интерфейсе рендерится только SevErr.
type Severity int

const (
	SevErr Severity = iota
	SevWarn
	SevInfo
)

// Err — структурированная ошибка: ветка дерева + аргументы шаблона +
// исходная причина.
type Err struct {
	Domain string
	Code   string
	Args   []any
	Sev    Severity
	cause  error
}

// registry — дерево текстов: домен → код → шаблон заголовка. Единственное
// место, где живут формулировки; добавление ошибки = добавление листа сюда.
var registry = map[string]map[string]string{
	"daemon": {
		"start_failed":   "Демон не запустился",
		"lock_busy":      "Запущена вторая копия демона",
		"elevate_denied": "Права администратора не получены",
		"connect_failed": "Подключение не выполнено",
	},
	"ipc": {
		"unreachable":   "Нет связи с демоном",
		"timeout":       "Демон не ответил вовремя",
		"devlog_failed": "Журнал отладки не получен",
	},
	"core": {
		"start_failed":       "Ядро не запустилось",
		"crashed":            "Ядро завершилось (exit %s)",
		"status_unavailable": "Статус ядра недоступен",
		"not_running":        "Ядро не запущено",
	},
	"config": {
		"build_failed": "Конфиг не собран",
		"geo_missing":  "Геобазы %s не скачаны",
		"geo_download": "Скачивание геобаз не завершилось",
		"raw_invalid":  "Сырой JSON не читается",
	},
	"tun": {
		"prepare_failed": "TUN не подготовлен",
	},
	"parse": {
		"uri_invalid":  "Ссылка не распознана",
		"json_invalid": "JSON не читается",
	},
	"sub": {
		"sync_failed": "Обновление подписки не завершилось",
	},
	"net": {
		"port_busy": "Порт %s занят",
	},
	"ui": {
		"editor_open":          "Редактор не открыт",
		"export_failed":        "Экспорт не выполнен",
		"import_failed":        "Импорт не выполнен",
		"autostart_failed":     "Автозапуск не переключён",
		"license_open":         "Файл лицензий не открыт",
		"store_save":           "Настройки не сохранены",
		"dev_file":             "Отчёт не сохранён (%s)",
		"dev_view":             "Отчёт не открыт (%s)",
		"rule_save_failed":     "Правило не сохранено",
		"provider_save_failed": "Провайдер не сохранён",
		"delete_last_profile":  "Удаление последнего профиля недоступно",
		"delete_last_provider": "Удаление последнего провайдера недоступно",
		"delete_via_subs":      "Удаление профиля подписки — во вкладке Подписки",
		"empty_servers":        "Список серверов пуст",
		"form_url":             "URL подписки не заполнен",
		"form_url_scheme":      "URL не начинается с http:// или https://",
		"form_name":            "Название профиля не заполнено",
		"form_value":           "Значение не заполнено",
		"form_attrs":           "attrs: нарушен формат ключ=значение",
		"form_provider":        "Не заполнены имя и ссылки геобаз (.dat)",
		"form_link":            "Ссылка не заполнена",
		"form_json":            "JSON не заполнен",
		"form_empty":           "Ввод пуст",
		"form_port":            "Порт вне диапазона %d–65535",
		"form_auth":            "Не заполнены логин и пароль прокси",
		"input_unrecognized":   "Ввод не распознан (ссылка, JSON, файл)",
	},
}

// New — ошибка уровня error (рендерится в интерфейсе).
func New(domain, code string, cause error, args ...any) *Err {
	return &Err{Domain: domain, Code: code, Args: args, Sev: SevErr, cause: cause}
}

// Warn — уровень warn: только журнал, интерфейс не показывает.
func Warn(domain, code string, cause error, args ...any) *Err {
	return &Err{Domain: domain, Code: code, Args: args, Sev: SevWarn, cause: cause}
}

// Info — уровень info: только журнал.
func Info(domain, code string, args ...any) *Err {
	return &Err{Domain: domain, Code: code, Args: args, Sev: SevInfo}
}

// Title — заголовок из дерева, отформатированный аргументами. Код вне
// реестра даёт нейтральную констатацию — детали остаются в Error().
func (e *Err) Title() string {
	if t, ok := registry[e.Domain][e.Code]; ok {
		if len(e.Args) > 0 {
			return fmt.Sprintf(t, e.Args...)
		}
		return t
	}
	return "Сбой не классифицирован"
}

// User — пользовательский вид: «домен/код/заголовок».
func (e *Err) User() string {
	return e.Domain + "/" + e.Code + "/" + e.Title()
}

// Error — полный вид с цепочкой причин: для журнала и отладки.
func (e *Err) Error() string {
	if e.cause == nil {
		return e.User()
	}
	return e.User() + ": " + e.cause.Error()
}

// Unwrap — доступ к исходной причине (errors.Is/As).
func (e *Err) Unwrap() error { return e.cause }

// Cause — исходная причина.
func (e *Err) Cause() error { return e.cause }

// SevOf — уровень произвольной ошибки: *apperr.Err даёт свой, остальные
// считаются ошибками.
func SevOf(err error) Severity {
	var e *Err
	if errors.As(err, &e) {
		return e.Sev
	}
	return SevErr
}
