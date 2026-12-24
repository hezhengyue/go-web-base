// Package ctxutil holds the small set of request-scoped values shared by
// middleware and handlers.
package ctxutil

import (
	"context"

	"github.com/your-org/go-web-base/internal/platform/session"
)

type key int

const (
	keyRequestID key = iota
	keyClientIP
	keySession
)

// WithRequestID attaches the validated request id.
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, keyRequestID, id)
}

// RequestID returns the request id, or "" when the middleware is absent.
func RequestID(ctx context.Context) string {
	v, _ := ctx.Value(keyRequestID).(string)
	return v
}

// WithClientIP attaches the resolved client IP (never taken from a header
// unless the direct peer is a trusted proxy).
func WithClientIP(ctx context.Context, ip string) context.Context {
	return context.WithValue(ctx, keyClientIP, ip)
}

// ClientIP returns the resolved client IP.
func ClientIP(ctx context.Context) string {
	v, _ := ctx.Value(keyClientIP).(string)
	return v
}

// WithSession attaches the current session info. Anonymous requests carry a
// zero-value SessionInfo.
func WithSession(ctx context.Context, s session.SessionInfo) context.Context {
	return context.WithValue(ctx, keySession, s)
}

// Session returns the current session info.
func Session(ctx context.Context) session.SessionInfo {
	v, _ := ctx.Value(keySession).(session.SessionInfo)
	return v
}
