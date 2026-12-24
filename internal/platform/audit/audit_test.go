package audit

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/your-org/go-web-base/internal/store"
)

func testRecorder(t *testing.T) (*Recorder, *sql.DB) {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec(`CREATE TABLE audit_logs (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		event_type TEXT NOT NULL CHECK (event_type IN ('authentication','authorization','data_change','security','system')),
		module TEXT NOT NULL,
		action TEXT NOT NULL,
		outcome TEXT NOT NULL CHECK (outcome IN ('success','failure')),
		actor_id INTEGER,
		actor_name TEXT NOT NULL DEFAULT '',
		target_type TEXT NOT NULL DEFAULT '',
		target_id TEXT NOT NULL DEFAULT '',
		ip TEXT NOT NULL DEFAULT '',
		user_agent TEXT NOT NULL DEFAULT '',
		request_id TEXT NOT NULL DEFAULT '',
		detail TEXT NOT NULL DEFAULT '{}',
		created_at INTEGER NOT NULL
	)`)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	return New(store.New(db), log), db
}

func TestRecordAcceptsAllAllowedTypesAndOutcomes(t *testing.T) {
	rec, db := testRecorder(t)
	types := []string{EventAuthentication, EventAuthorization, EventDataChange, EventSecurity, EventSystem}
	for _, typ := range types {
		for _, outcome := range []string{OutcomeSuccess, OutcomeFailure} {
			if err := rec.Record(context.Background(), Event{
				EventType: typ, Module: "test", Action: "write", Outcome: outcome,
			}); err != nil {
				t.Fatalf("Record(%s/%s) = %v", typ, outcome, err)
			}
		}
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM audit_logs`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != len(types)*2 {
		t.Fatalf("audit rows = %d, want %d", count, len(types)*2)
	}
}

func TestRecordRejectsInvalidEnumBeforeSQL(t *testing.T) {
	rec, db := testRecorder(t)
	cases := []Event{
		{EventType: "data", Module: "test", Action: "write", Outcome: OutcomeSuccess},
		{EventType: "", Module: "test", Action: "write", Outcome: OutcomeSuccess},
		{EventType: EventSystem, Module: "test", Action: "write", Outcome: "ok"},
		{EventType: EventSystem, Module: "test", Action: "write", Outcome: ""},
	}
	for _, ev := range cases {
		err := rec.Record(context.Background(), ev)
		if err == nil {
			t.Fatalf("Record(%q/%q) accepted", ev.EventType, ev.Outcome)
		}
		if !strings.Contains(err.Error(), "不合法") {
			t.Fatalf("Record error = %v", err)
		}
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM audit_logs`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("invalid events wrote %d rows", count)
	}
}
