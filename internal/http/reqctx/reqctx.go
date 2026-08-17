package reqctx

import (
	"context"
	"errors"
)

type ctxKey int

const (
	requestIDKey ctxKey = iota
	subjectKey
)

func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDKey, id)
}

func RequestID(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey).(string)
	return id
}

func WithSubject(ctx context.Context, sub string) context.Context {
	return context.WithValue(ctx, subjectKey, sub)
}

func Subject(ctx context.Context) string {
	sub, _ := ctx.Value(subjectKey).(string)

	return sub
}

func TimedOut(ctx context.Context) bool {
	return errors.Is(ctx.Err(), context.DeadlineExceeded)
}
