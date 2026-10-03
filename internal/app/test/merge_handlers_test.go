package app_test

import (
	"context"
	"strings"
	"testing"

	. "gin-boilerplate/internal/app"
	"gin-boilerplate/internal/messaging"
)

func handlerNamed(name string, got *string) messaging.Handler {
	return func(context.Context, messaging.Message) error {
		*got = name

		return nil
	}
}

func TestHandlersFromEveryModuleAreKept(t *testing.T) {
	var called string
	merged := MergeHandler(
		map[string]messaging.Handler{"a.created": handlerNamed("a", &called)},
		map[string]messaging.Handler{"b.created": handlerNamed("b", &called)},
	)

	if len(merged) != 2 {
		t.Fatalf("merged %d handlers, want 2", len(merged))
	}
	for key, want := range map[string]string{"a.created": "a", "b.created": "b"} {
		h, ok := merged[key]
		if !ok {
			t.Errorf("%s is missing: its messages would be dead-lettered as unhandled", key)

			continue
		}
		_ = h(context.Background(), messaging.Message{})
		if called != want {
			t.Errorf("%s ran the handler of %q, want %q", key, called, want)
		}
	}
}

func TestTwoModulesClaimingOneRoutingKeyStopTheBoot(t *testing.T) {
	var called string
	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("no panic: the second handler silently replaced the first, and one module " +
				"would never see its own events")
		}
		if msg, _ := r.(string); !strings.Contains(msg, "a.created") {
			t.Errorf("panic = %v, want it to name the routing key", r)
		}
	}()

	MergeHandler(
		map[string]messaging.Handler{"a.created": handlerNamed("a", &called)},
		map[string]messaging.Handler{"a.created": handlerNamed("b", &called)},
	)
}

func TestNoModulesMergeToAnEmptyMap(t *testing.T) {
	if merged := MergeHandler(); merged == nil || len(merged) != 0 {
		t.Errorf("MergeHandler() = %v, want an empty, non-nil map", merged)
	}
}
