package example_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	. "gin-boilerplate/internal/example"
)

func TestADisabledCacheRemembersNothing(t *testing.T) {
	c := NewCache(nil, "ns")
	ctx := context.Background()

	c.SetRequest(ctx, Request{ID: "r1"})
	if _, hit := c.Request(ctx, "r1"); hit {
		t.Error("a disabled cache returned a hit")
	}
	c.DropRequest(ctx, "r1")
}

func TestADisabledStorageRefusesInsteadOfPanicking(t *testing.T) {
	s := NewStorage(nil, "bucket")
	ctx := context.Background()

	if err := s.Put(ctx, "k", strings.NewReader("x"), 1, "image/png"); !errors.Is(err, ErrStorageDisabled) {
		t.Errorf("Put = %v, want ErrStorageDisabled", err)
	}
	if _, err := s.URL(ctx, "k", time.Minute); !errors.Is(err, ErrStorageDisabled) {
		t.Errorf("URL = %v, want ErrStorageDisabled", err)
	}
}
