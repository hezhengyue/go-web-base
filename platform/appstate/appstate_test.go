package appstate

import (
	"testing"
)

func TestUpdatePublishesWholeSnapshot(t *testing.T) {
	Publish(Snapshot{SiteName: "A", Logo: "a.png", PasswordMinLength: 12})
	Update(func(s *Snapshot) {
		s.SiteName = "B"
		s.PasswordMinLength = 16
	})
	got := Current()
	if got.SiteName != "B" || got.Logo != "a.png" || got.PasswordMinLength != 16 {
		t.Fatalf("partial snapshot published: %+v", got)
	}
}

func TestUpdateClonesPasswordClasses(t *testing.T) {
	Publish(Snapshot{SiteName: "A", PasswordClasses: []string{"upper"}})
	Update(func(s *Snapshot) { s.PasswordClasses[0] = "digit" })
	if got := Current().PasswordClasses; len(got) != 1 || got[0] != "digit" {
		t.Fatalf("update not applied: %v", got)
	}
	// 已发布的旧快照不能被后续修改影响。
	old := Current()
	Update(func(s *Snapshot) { s.PasswordClasses[0] = "lower" })
	if old.PasswordClasses[0] != "digit" {
		t.Fatal("previously published snapshot was mutated through a shared slice")
	}
}

func TestSafeBrandName(t *testing.T) {
	for _, raw := range []string{"", " ../secret", "a/b.png", `a\b.png`, "a..b"} {
		if got := SafeBrandName(raw); got != "" {
			t.Fatalf("SafeBrandName(%q)=%q, want empty", raw, got)
		}
	}
	if got := SafeBrandName("  logo-123.png "); got != "logo-123.png" {
		t.Fatalf("SafeBrandName trimmed = %q", got)
	}
	Publish(Snapshot{SiteName: ""})
	if got := Current().SiteName; got != "GoWeb" {
		t.Fatalf("empty site name = %q, want GoWeb", got)
	}
}
