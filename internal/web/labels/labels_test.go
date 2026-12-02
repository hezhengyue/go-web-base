package labels

import "testing"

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
