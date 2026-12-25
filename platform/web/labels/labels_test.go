package labels

import (
	"fmt"
	"testing"
	"time"
)

func TestDetailFormatsKnownKeysInOrder(t *testing.T) {
	raw := `{"new_role":"operator","previous_role":"admin","username":"test"}`
	got := Detail(raw)
	want := "用户名：test；原角色：admin；新角色：operator"
	if got != want {
		t.Fatalf("Detail() = %q, want %q", got, want)
	}
}

func TestDetailTranslatesEnumsAndSkipsEmpty(t *testing.T) {
	raw := `{"username":"alice","new_status":"active","previous_status":"","error":null}`
	got := Detail(raw)
	want := "用户名：alice；新状态：启用中"
	if got != want {
		t.Fatalf("Detail() = %q, want %q", got, want)
	}
}

func TestDetailKeepsUnknownKeys(t *testing.T) {
	raw := `{"username":"bob","trace_id":"abc","count":3}`
	got := Detail(raw)
	want := "用户名：bob；数量：3；trace_id：abc"
	if got != want {
		t.Fatalf("Detail() = %q, want %q", got, want)
	}
}

func TestDetailFormatsSecuritySnapshotFields(t *testing.T) {
	ts := int64(1700000000)
	raw := fmt.Sprintf(`{"role_name":"系统管理员","deleted":true,"retention_days":180,"valid_days":90,"failed_attempts":2,"locked_until":0,"changed_at":%d,"expired_at":%d}`, ts, ts)
	got := Detail(raw)
	want := "角色名称：系统管理员；失败次数：2；锁定至：未锁定；删除：是；保留天数：180；有效天数：90；修改时间：" +
		time.Unix(ts, 0).Format("2006-01-02 15:04:05") + "；过期时间：" +
		time.Unix(ts, 0).Format("2006-01-02 15:04:05")
	if got != want {
		t.Fatalf("Detail() = %q, want %q", got, want)
	}
}

func TestDetailDistinguishesPermanentLock(t *testing.T) {
	got := Detail(`{"username":"alice","locked_until":-1}`)
	if want := "用户名：alice；锁定至：永久锁定"; got != want {
		t.Fatalf("Detail() = %q, want %q", got, want)
	}
}

func TestDetailEmptyAndBroken(t *testing.T) {
	for _, raw := range []string{"", "  ", "{}", "null"} {
		if got := Detail(raw); got != "" {
			t.Fatalf("Detail(%q) = %q, want empty", raw, got)
		}
	}
	if got := Detail("not-json"); got != "not-json" {
		t.Fatalf("broken detail should pass through, got %q", got)
	}
}
