// Package timeouts is the single place where connection-layer and route-layer
// time budgets are defined. Keeping them together makes the "child budget must
// be shorter than its parent" invariant checkable instead of a comment in two
// different packages.
package timeouts

import "time"

const (
	// ServerRead / ServerWrite are http.Server absolute deadlines; they do not
	// extend while a response is being written (backup downloads set their own
	// per-response write deadline inside the handler).
	ServerRead  = 60 * time.Second
	ServerWrite = 40 * time.Second
	// ServerIdle bounds keep-alive waiting for the next request.
	ServerIdle = 60 * time.Second
	// MaxRoute is the longest route-level request context budget (multipart
	// uploads, SMTP test mail). It must be shorter than ServerWrite so a
	// response can still be written after the handler returns.
	MaxRoute = 30 * time.Second
	// MailTest is the handler's own cap for the synchronous SMTP round trip.
	// It is deliberately shorter than MaxRoute: the parent request context
	// also covers form parsing and response rendering, so an equal value
	// would never fire first and was only a paper constraint.
	MailTest = 20 * time.Second
)
