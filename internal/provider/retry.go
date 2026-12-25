package provider

import "context"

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
