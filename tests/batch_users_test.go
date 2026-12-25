package tests

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hezhengyue/go-web-base/internal/store"
)

func TestBatchUsersDisableAndRejectSuperAdmin(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	q := store.New(db)
	now := time.Now().Unix()
	target, err := q.CreateUser(ctx, store.CreateUserParams{
		Username: "batchu", DisplayName: "批量用户", PasswordHash: "unused",
		Status: "active", MustChangePassword: 0, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	cookie, csrf := makeSession(t, db, cfg, "admin")

	form := url.Values{"_csrf": {csrf}, "action": {"disable"}, "ids": {strconv.FormatInt(target.ID, 10)}, "page_size": {"10"}}
	rec := request(h, http.MethodPost, "/admin/users/batch", strings.NewReader(form.Encode()), cookie, csrf, false)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("batch disable normal user status = %d, want 303; body=%s", rec.Code, rec.Body.String())
	}
	got, err := q.GetUserByID(ctx, target.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "disabled" {
		t.Fatalf("target status = %q, want disabled", got.Status)
	}

	admin := adminID(t, db)
	form.Set("ids", strconv.FormatInt(admin, 10))
	rec = request(h, http.MethodPost, "/admin/users/batch", strings.NewReader(form.Encode()), cookie, csrf, false)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("batch super admin status = %d, want 400", rec.Code)
	}
	gotAdmin, err := q.GetUserByID(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	if gotAdmin.Status != "active" {
		t.Fatalf("super admin status = %q, want active", gotAdmin.Status)
	}
}
