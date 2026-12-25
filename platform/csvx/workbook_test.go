package csvx

import "testing"

func TestWorkbookKind(t *testing.T) {
	cases := []struct {
		name string
		head []byte
		want string
	}{
		{"xlsx", []byte{'P', 'K', 0x03, 0x04}, "xlsx"},
		{"xls", []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}, "xls"},
		{"csv", []byte("用户名,邮箱\n"), ""},
		{"empty", nil, ""},
		{"truncated xlsx", []byte{'P', 'K'}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := WorkbookKind(tc.head); got != tc.want {
				t.Fatalf("WorkbookKind = %q, want %q", got, tc.want)
			}
		})
	}
}
