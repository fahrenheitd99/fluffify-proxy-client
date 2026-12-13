package apperr

import (
	"errors"
	"testing"
)

func TestUserFormat(t *testing.T) {
	e := New("core", "crashed", errors.New("signal: killed"), "1")
	want := "core/crashed/Ядро завершилось (exit 1)"
	if got := e.User(); got != want {
		t.Fatalf("User() = %q, ждали %q", got, want)
	}
}

func TestErrorIncludesCause(t *testing.T) {
	cause := errors.New("exit status 1")
	e := New("daemon", "start_failed", cause)
	got := e.Error()
	want := "daemon/start_failed/Демон не запустился: exit status 1"
	if got != want {
		t.Fatalf("Error() = %q, ждали %q", got, want)
	}
	if !errors.Is(e, cause) {
		t.Fatal("Unwrap должен давать исходную причину")
	}
}

func TestUnknownCode(t *testing.T) {
	e := New("nope", "missing", nil)
	if got, want := e.User(), "nope/missing/Сбой не классифицирован"; got != want {
		t.Fatalf("User() = %q, ждали %q", got, want)
	}
}

func TestSeverities(t *testing.T) {
	if SevOf(New("ui", "form_empty", nil)) != SevErr {
		t.Fatal("New должен быть SevErr")
	}
	if SevOf(Warn("ui", "form_empty", nil)) != SevWarn {
		t.Fatal("Warn должен быть SevWarn")
	}
	if SevOf(Info("ui", "form_empty")) != SevInfo {
		t.Fatal("Info должен быть SevInfo")
	}
	if SevOf(errors.New("plain")) != SevErr {
		t.Fatal("плоская ошибка считается SevErr")
	}
}
