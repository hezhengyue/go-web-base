package app

import (
	"net/http"
	"strings"
	"testing"

	"github.com/hezhengyue/go-web-base/platform/rbac"
	"github.com/hezhengyue/go-web-base/platform/web/routes"
)

func testModules() (*routes.Mux, *routes.Mux, *routes.Mux, *routes.Mux, *routes.Mux, []routeDef) {
	a := routes.New()
	a.HandleFunc("GET /login", func(w http.ResponseWriter, r *http.Request) {})
	a.HandleFunc("POST /login", func(w http.ResponseWriter, r *http.Request) {})
	a.HandleFunc("POST /logout", func(w http.ResponseWriter, r *http.Request) {})
	u := routes.New()
	for _, p := range []string{"GET /account", "POST /account/password", "GET /admin/users", "GET /admin/roles"} {
		u.HandleFunc(p, func(w http.ResponseWriter, r *http.Request) {})
	}
	s := routes.New()
	s.HandleFunc("GET /admin/settings", func(w http.ResponseWriter, r *http.Request) {})
	au := routes.New()
	au.HandleFunc("GET /admin/audit", func(w http.ResponseWriter, r *http.Request) {})
	b := routes.New()
	b.HandleFunc("GET /admin/backups", func(w http.ResponseWriter, r *http.Request) {})
	defs := []routeDef{
		{Pattern: "GET /login", Guard: guardPublic, Module: a},
		{Pattern: "POST /login", Guard: guardPublic, Module: a},
		{Pattern: "POST /logout", Guard: guardAuth, Module: a},
		{Pattern: "GET /account", Guard: guardAuth, Module: u},
		{Pattern: "POST /account/password", Guard: guardAuth, Module: u},
		{Pattern: "GET /admin/users", Guard: guardPermission, Permission: rbac.PermUsersRead, Module: u},
		{Pattern: "GET /admin/roles", Guard: guardAdmin, Module: u},
		{Pattern: "GET /admin/settings", Guard: guardPermission, Permission: rbac.PermSettingsRead, Module: s},
		{Pattern: "GET /admin/audit", Guard: guardPermission, Permission: rbac.PermAuditRead, Module: au},
		{Pattern: "GET /admin/backups", Guard: guardAdmin, Module: b},
	}
	return a, u, s, au, b, defs
}

func TestValidateRouteTableAcceptsCompleteTable(t *testing.T) {
	_, _, _, _, _, defs := testModules()
	modules := distinctModules(defs)
	if err := validateRouteTable(defs, modules); err != nil {
		t.Fatalf("complete table rejected: %v", err)
	}
}

func distinctModules(defs []routeDef) []*routes.Mux {
	out := []*routes.Mux{}
	for _, d := range defs {
		found := false
		for _, m := range out {
			if m == d.Module {
				found = true
			}
		}
		if !found {
			out = append(out, d.Module)
		}
	}
	return out
}

func TestValidateRouteTableRejectsMissingPermissionDeclaration(t *testing.T) {
	a, u, s, au, b, defs := testModules()
	_ = a
	_ = s
	_ = au
	_ = b
	// 模拟"模块里新增了子路由，但忘记在权限表里登记"。
	u.HandleFunc("POST /admin/users/secret", func(w http.ResponseWriter, r *http.Request) {})
	err := validateRouteTable(defs, distinctModules(defs))
	if err == nil || !strings.Contains(err.Error(), "权限表没有声明") {
		t.Fatalf("missing declaration not rejected: %v", err)
	}
}

func TestValidateRouteTableRejectsStaleAndDuplicateDeclarations(t *testing.T) {
	_, _, _, _, _, defs := testModules()
	stale := append([]routeDef{}, defs...)
	stale = append(stale, routeDef{Pattern: "GET /admin/ghost", Guard: guardAdmin, Module: defs[0].Module})
	if err := validateRouteTable(stale, distinctModules(stale)); err == nil || !strings.Contains(err.Error(), "并未注册") {
		t.Fatalf("stale declaration not rejected: %v", err)
	}
	dup := append([]routeDef{}, defs...)
	dup = append(dup, defs[5])
	if err := validateRouteTable(dup, distinctModules(dup)); err == nil || !strings.Contains(err.Error(), "重复声明") {
		t.Fatalf("duplicate declaration not rejected: %v", err)
	}
}

func TestValidateRouteTableRejectsUnknownPermissionAndGuardConflict(t *testing.T) {
	_, _, _, _, _, defs := testModules()
	bad := append([]routeDef{}, defs...)
	bad[5] = routeDef{Pattern: "GET /admin/users", Guard: guardPermission, Permission: "users:super", Module: defs[5].Module}
	if err := validateRouteTable(bad, distinctModules(bad)); err == nil || !strings.Contains(err.Error(), "权限目录") {
		t.Fatalf("unknown permission not rejected: %v", err)
	}
	bad[5] = routeDef{Pattern: "GET /admin/users", Guard: guardAdmin, Permission: rbac.PermUsersRead, Module: defs[5].Module}
	if err := validateRouteTable(bad, distinctModules(bad)); err == nil || !strings.Contains(err.Error(), "冲突") {
		t.Fatalf("guard/permission conflict not rejected: %v", err)
	}
}

func TestRegisterBusinessReturnsErrorForInvalidOrConflictingPatterns(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})
	cases := []struct {
		name    string
		pattern string
	}{
		{name: "invalid pattern", pattern: "BAD"},
		{name: "conflicting wildcard", pattern: "GET /admin/devices/{name}"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defs := []routeDef{
				{Pattern: "GET /login", Guard: guardPublic, Handler: h},
				{Pattern: "GET /admin/devices/{id}", Guard: guardPublic, Handler: h},
				{Pattern: tc.pattern, Guard: guardPublic, Handler: h},
			}
			_, err := registerBusiness(defs, guards{}, h)
			if err == nil || !strings.Contains(err.Error(), "注册失败") {
				t.Fatalf("expected route registration error, got %v", err)
			}
		})
	}
}
