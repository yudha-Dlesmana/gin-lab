package app

import (
	"errors"
	"slices"
	"testing"
)

func TestCloseAllRunsInReverseOrder(t *testing.T) {
	var order []string

	a := &App{closers: []func() error{
		func() error { order = append(order, "postgres"); return nil },
		func() error { order = append(order, "redis"); return nil },
		func() error { order = append(order, "minio"); return nil },
	}}

	if err := a.closeAll(); err != nil {
		t.Fatalf("closeAll() = %v, want nil", err)
	}

	want := []string{"minio", "redis", "postgres"}
	if !slices.Equal(order, want) {
		t.Errorf("order = %v, want %v", order, want)
	}
}

func TestCloseAllContinuesAfterFailure(t *testing.T) {
	failure := errors.New("close failed")
	closed := 0

	a := &App{closers: []func() error{
		func() error { closed++; return nil },
		func() error { closed++; return failure },
		func() error { closed++; return nil },
	}}

	err := a.closeAll()

	if closed != 3 {
		t.Errorf("close = %d, want 3: failing closer must not stop the rest", closed)
	}
	if !errors.Is(err, failure) {
		t.Errorf("closeAll() = %v, want %v", err, failure)
	}
}

func TestCloseAllIsIdempotent(t *testing.T) {
	calls := 0
	a := &App{closers: []func() error{
		func() error { calls++; return nil },
	}}

	_ = a.closeAll()
	_ = a.closeAll()

	if calls != 1 {
		t.Errorf("closer called %d times, want 1", calls)
	}
}
