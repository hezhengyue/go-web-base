package main

import "testing"

func TestParseResetAdminArgs(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		wantUser string
		wantErr  bool
	}{
		{name: "default", args: nil, wantUser: "admin"},
		{name: "username", args: []string{"ops"}, wantUser: "ops"},
		{name: "blank username falls back", args: []string{"  "}, wantUser: "admin"},
		// 不再接受任何密码参数：固定密码会进 shell history / 进程列表。
		{name: "password stdin rejected", args: []string{"admin", "--password-stdin"}, wantErr: true},
		{name: "unknown flag", args: []string{"--password"}, wantErr: true},
		{name: "two usernames", args: []string{"a", "b"}, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			user, err := parseResetAdminArgs(tc.args)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if tc.wantErr {
				return
			}
			if user != tc.wantUser {
				t.Fatalf("user = %q, want %q", user, tc.wantUser)
			}
		})
	}
}
