package reqctx_test

import (
	"context"
	"testing"

	. "gin-boilerplate/internal/http/reqctx"
)

func TestRequestIDRoundTrip(t *testing.T) {
	ctx := WithRequestID(context.Background(), "abc123")

	if got := RequestID(ctx); got != "abc123" {
		t.Errorf("RequestID() = %q, want %q", got, "abc123")
	}
}

func TestRequestIDAbsent(t *testing.T) {
	if got := RequestID(context.Background()); got != "" {
		t.Errorf("RequestID() = %q, want empty string", got)
	}
}

func TestSubjectRoundTrip(t *testing.T) {
	ctx := WithSubject(context.Background(), "user-42")

	if got := Subject(ctx); got != "user-42" {
		t.Errorf("Subject() = %q, want %q", got, "user-42")
	}
}

func TestSubjectAbsent(t *testing.T) {
	if got := Subject(context.Background()); got != "" {
		t.Errorf("Subject() = %q, want empty string: an anonymous request has no subject, and "+
			"the access log omits the field rather than logging an empty one", got)
	}
}

func TestRequestIDAndSubjectDoNotShareAKey(t *testing.T) {
	ctx := WithSubject(WithRequestID(context.Background(), "abc123"), "user-42")

	if got := RequestID(ctx); got != "abc123" {
		t.Errorf("RequestID() = %q, want %q: the two keys collided, so one value overwrote the "+
			"other", got, "abc123")
	}
	if got := Subject(ctx); got != "user-42" {
		t.Errorf("Subject() = %q, want %q", got, "user-42")
	}
}
