// Package appstate holds the process-wide runtime state derived from app
// settings: site name, branding file names, password policy and the flash
// cookie name.
//
// These values used to live in three unrelated package-level atomics
// (applayout, security, flash) that were rebound independently by every
// NewHandler call. A settings refresh could therefore publish a half-updated
// combination, and two handlers assembled concurrently could interleave their
// writes. Here they are one immutable snapshot published with a single atomic
// store, and updates are serialized.
//
// Scope: one application instance per process. Cookie names include the
// listener port so that several *processes* on one host stay independent;
// running two different instances inside one process is rejected by app.
package appstate

import (
	"strings"
	"sync"
	"sync/atomic"
)

// Snapshot is immutable once published. Password policy is kept as plain
// fields to avoid an import cycle with the security package.
type Snapshot struct {
	SiteName          string
	Logo              string
	Favicon           string
	FlashCookieName   string
	PasswordMinLength int
	PasswordClasses   []string
	// BoundAddr 是最后一次装配 handler 的监听地址，仅用于诊断：同一进程
	// 出现两个不同地址说明调用方误以为进程内可以多实例。
	BoundAddr string
}

var (
	current atomic.Pointer[Snapshot]
	mu      sync.Mutex // serializes read-modify-publish in Update
)

func init() {
	current.Store(&Snapshot{SiteName: "GoWeb"})
}

// Current returns the last published snapshot. It never returns nil.
func Current() Snapshot {
	if s := current.Load(); s != nil {
		return *s
	}
	return Snapshot{SiteName: "GoWeb"}
}

// Publish replaces the whole snapshot in one atomic store.
func Publish(s Snapshot) {
	if s.SiteName == "" {
		s.SiteName = "GoWeb"
	}
	current.Store(&s)
}

// Update applies fn to a copy of the current snapshot, then publishes it once.
// Callers must not retain the slice in fn; PasswordClasses is cloned on read.
func Update(fn func(*Snapshot)) {
	mu.Lock()
	defer mu.Unlock()
	s := Current()
	s.PasswordClasses = append([]string(nil), s.PasswordClasses...)
	fn(&s)
	Publish(s)
}

// SafeBrandName rejects anything that is not a flat, generated file name.
func SafeBrandName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" || strings.ContainsAny(name, "/\\") || strings.Contains(name, "..") {
		return ""
	}
	return name
}
