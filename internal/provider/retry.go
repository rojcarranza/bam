package provider

import (
	"context"
	"errors"
)

// ErrNotSent marks a write that never reached Bamboo: an interrupt came first
// or no connection could be made. Sending it again cannot do it twice.
var ErrNotSent = errors.New("nothing was sent")

// ErrNoAnswer marks a write that was sent and whose outcome is unknown: the
// connection broke, or something in front of Bamboo answered in its place.
// Sending it again could do it twice.
var ErrNoAnswer = errors.New("the answer from Bamboo was lost")

type retryUntilKey struct{}

// WithRetryUntil has a provider give up waiting to send a request again once
// until ends, while the request itself still runs under ctx.
func WithRetryUntil(ctx, until context.Context) context.Context {
	return context.WithValue(ctx, retryUntilKey{}, until)
}

// RetryUntil is the context whose end stops retries under ctx: ctx itself
// unless WithRetryUntil set another.
func RetryUntil(ctx context.Context) context.Context {
	if u, ok := ctx.Value(retryUntilKey{}).(context.Context); ok {
		return u
	}
	return ctx
}
