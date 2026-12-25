package tests

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/hezhengyue/go-web-base/internal/store"
	"github.com/hezhengyue/go-web-base/internal/users"
)

// 邮箱在服务层统一规范化（去空白 + 小写）；空邮箱不占用唯一索引。
func TestUserEmailNormalisedAndOptional(t *testing.T) {
	db, _ := newDB(t)
	ctx := context.Background()
	q := store.New(db)

	id, err := users.CreateUserTx(ctx, db, q, nil, users.CreateUserInput{
		Username: "mailer1", DisplayName: "Mailer One", Email: "  Alice@Example.COM ",
		Password: testPassword, Actor: adminActor(),
	})
	if err != nil {
		t.Fatal(err)
	}
	var stored string
	if err := db.QueryRow(`SELECT email FROM users WHERE id = ?`, id).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != "alice@example.com" {
		t.Fatalf("email stored = %q, want lower-case trimmed", stored)
	}

	// 第二个用户不填邮箱：不能撞唯一索引。
	if _, err := users.CreateUserTx(ctx, db, q, nil, users.CreateUserInput{
		Username: "mailer2", DisplayName: "Mailer Two", Password: testPassword, Actor: adminActor(),
	}); err != nil {
		t.Fatalf("second user without email: %v", err)
	}
}

// 同一邮箱不能挂在两个账号上，创建和改资料都要拦住，并且是可识别的哨兵错误。
func TestUserEmailMustBeUnique(t *testing.T) {
	db, _ := newDB(t)
	ctx := context.Background()
	q := store.New(db)

	if _, err := users.CreateUserTx(ctx, db, q, nil, users.CreateUserInput{
		Username: "dup1", DisplayName: "Dup One", Email: "dup@example.com",
		Password: testPassword, Actor: adminActor(),
	}); err != nil {
		t.Fatal(err)
	}
	_, err := users.CreateUserTx(ctx, db, q, nil, users.CreateUserInput{
		Username: "dup2", DisplayName: "Dup Two", Email: "DUP@example.com",
		Password: testPassword, Actor: adminActor(),
	})
	if !errors.Is(err, users.ErrDuplicateEmail) {
		t.Fatalf("duplicate create err = %v, want ErrDuplicateEmail", err)
	}

	second, err := users.CreateUserTx(ctx, db, q, nil, users.CreateUserInput{
		Username: "dup3", DisplayName: "Dup Three", Email: "other@example.com",
		Password: testPassword, Actor: adminActor(),
	})
	if err != nil {
		t.Fatal(err)
	}
	// 改成别人的邮箱：拒绝。
	err = users.UpdateProfileTx(ctx, db, q, nil, second, "Dup Three", "dup@example.com", adminActor())
	if !errors.Is(err, users.ErrDuplicateEmail) {
		t.Fatalf("duplicate update err = %v, want ErrDuplicateEmail", err)
	}
	// 改成自己的邮箱（同样地址）：允许。
	if err := users.UpdateProfileTx(ctx, db, q, nil, second, "Dup Three", "other@example.com", adminActor()); err != nil {
		t.Fatalf("keeping own email: %v", err)
	}
	// 清空邮箱：允许，且不占用唯一索引。
	if err := users.UpdateProfileTx(ctx, db, q, nil, second, "Dup Three", "", adminActor()); err != nil {
		t.Fatalf("clearing email: %v", err)
	}
}

func TestUserEmailRejectsMalformed(t *testing.T) {
	db, _ := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	_, err := users.CreateUserTx(ctx, db, q, nil, users.CreateUserInput{
		Username: "bademail", DisplayName: "Bad Email", Email: "not-an-email",
		Password: testPassword, Actor: adminActor(),
	})
	if err == nil {
		t.Fatal("malformed email was accepted")
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM users WHERE username = 'bademail'`).Scan(&n); err != nil && !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("user was created despite malformed email")
	}
}
