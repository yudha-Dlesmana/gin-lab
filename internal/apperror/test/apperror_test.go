package apperror_test

import (
	"database/sql"
	"errors"
	"net/http"
	"testing"

	. "gin-boilerplate/internal/apperror"
)

func TestFromPlainError(t *testing.T) {
	cause := errors.New("boom")

	got := From(cause)

	if got.Code != CodeInternal {
		t.Errorf("Code = %q, want %q", got.Code, CodeInternal)
	}
	if !errors.Is(got, cause) {
		t.Error("From dropped the original error")
	}
}

func TestFromAppErrorKeepsInstance(t *testing.T) {
	want := NotFound("user not found")

	if got := From(want); got != want {
		t.Errorf("From returned a different instance: %#v", got)
	}
}

func TestHTTPStatusUnknownCode(t *testing.T) {
	e := New(Code("NOT_REGISTERED"), "x")

	if got := e.HTTPStatus(); got != http.StatusInternalServerError {
		t.Errorf("HTTPStatus() = %d, want %d", got, http.StatusInternalServerError)
	}
}

func TestWrapKeepsChain(t *testing.T) {
	e := Wrap(CodeNotFound, "user not found", sql.ErrNoRows)

	if !errors.Is(e, sql.ErrNoRows) {
		t.Error("errors.Is could not reach sql.ErrNoRows through Wrap")
	}
	if !IsCode(e, CodeNotFound) {
		t.Error("IsCode(CodeNotFound) = false, want true")
	}
}
