package main

import "testing"

func TestParseResetAdminArgs(t *testing.T) {
	cases := []struct {
		name      string
		args      []string
		wantUser  string
		wantStdin bool
		wantErr   bool
	}{
		{name: "default", args: nil, wantUser: "admin"},
		{name: "username", args: []string{"ops"}, wantUser: "ops"},
		{name: "stdin last", args: []string{"admin", "--password-stdin"}, wantUser: "admin", wantStdin: true},
		{name: "stdin first", args: []string{"--password-stdin", "ops"}, wantUser: "ops", wantStdin: true},
		{name: "blank username falls back", args: []string{"  "}, wantUser: "admin"},
		{name: "unknown flag", args: []string{"--password"}, wantErr: true},
		{name: "two usernames", args: []string{"a", "b"}, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			user, stdin, err := parseResetAdminArgs(tc.args)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if tc.wantErr {
				return
			}
			if user != tc.wantUser || stdin != tc.wantStdin {
				t.Fatalf("got (%q,%v), want (%q,%v)", user, stdin, tc.wantUser, tc.wantStdin)
			}
		})
	}
}
