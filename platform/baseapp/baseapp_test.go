package baseapp

import (
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/hezhengyue/go-web-base/platform/config"
	"github.com/hezhengyue/go-web-base/platform/rbac"
	"github.com/hezhengyue/go-web-base/platform/security"
	"github.com/hezhengyue/go-web-base/platform/settings"
	"github.com/hezhengyue/go-web-base/platform/web/appnav"
)

func TestValidateOptionsRejectsInvalidAppIDAndDuplicateModules(t *testing.T) {
	if err := validateOptions(Options{AppID: "Bad ID"}); err == nil {
		t.Fatal("expected invalid AppID error")
	}
	err := validateOptions(Options{AppID: "inventory", Modules: []Module{{Name: "a"}, {Name: "a"}}})
	if err == nil || !strings.Contains(err.Error(), "重复") {
		t.Fatalf("duplicate module err = %v", err)
	}
}

func TestServiceMetadataIndependentProducts(t *testing.T) {
	first, err := ServiceMetadata(Options{AppID: "inventory", DisplayName: "Inventory"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := ServiceMetadata(Options{AppID: "billing-center", DisplayName: "Billing Center"})
	if err != nil {
		t.Fatal(err)
	}
	if first.Name == second.Name || first.LinuxUser == second.LinuxUser {
		t.Fatalf("service identity collided: %+v vs %+v", first, second)
	}
	if first.Name != "inventory" || first.DisplayName != "Inventory" {
		t.Fatalf("unexpected inventory metadata: %+v", first)
	}
	if second.Name != "billing-center" || second.LinuxUser != "billing_center" {
		t.Fatalf("unexpected billing metadata: %+v", second)
	}
}

func TestRegistrationValidatorsRejectConflictsWithoutMutatingCatalog(t *testing.T) {
	t.Cleanup(func() {
		rbac.ResetCatalog()
		security.ResetDetailKeys()
		settings.ResetCatalog()
		appnav.Reset()
	})

	before := len(rbac.Codes())
	if err := rbac.Configure(rbac.ReadWriteModule("users", "冲突")); err == nil {
		t.Fatal("expected duplicate core permission module to fail")
	}
	if got := len(rbac.Codes()); got != before {
		t.Fatalf("failed rbac.Configure mutated catalog: %d -> %d", before, got)
	}

	if err := settings.Configure(settings.Definition{Key: "site_name", Label: "冲突"}); err == nil {
		t.Fatal("expected duplicate core setting to fail")
	}
	if err := appnav.Configure(appnav.NavItem{Label: "冲突", Href: "/admin/users"}); err == nil {
		t.Fatal("expected duplicate menu href to fail")
	}
	if err := security.ConfigureDetailKeys("password"); err == nil {
		t.Fatal("expected sensitive audit detail key to be rejected")
	}
	if err := security.ConfigureDetailKeys("device_id"); err != nil {
		t.Fatalf("valid audit detail key rejected: %v", err)
	}
	detail := security.BuildDetail(map[string]any{"device_id": "d-1", "unknown": "drop", "password": "secret"})
	if !strings.Contains(detail, `"device_id":"d-1"`) || strings.Contains(detail, "drop") || strings.Contains(detail, "secret") {
		t.Fatalf("audit detail whitelist/redaction wrong: %s", detail)
	}
}

func TestOpenRejectsConflictingBusinessRoutesAndRollsBackRegistries(t *testing.T) {
	cfg, err := config.LoadFrom(func(key string) string {
		switch key {
		case "APP_ENV":
			return "dev"
		case "ADDR":
			return "127.0.0.1:24443"
		case "TLS_MODE":
			return "false"
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg.SetAppDir(t.TempDir())
	beforeModules := rbac.Modules()
	beforeSettings := settings.Definitions()
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})
	_, err = Open(cfg, Options{
		AppID: "routeconflict",
		Modules: []Module{
			{Name: "a", Routes: []Route{{Pattern: "GET /admin/a/{id}", Guard: GuardAuth, Handler: h}}},
			{Name: "b", Routes: []Route{{Pattern: "GET /admin/a/{name}", Guard: GuardAuth, Handler: h}}},
		},
	})
	if err == nil || !strings.Contains(err.Error(), "注册失败") {
		t.Fatalf("expected route registration error, got %v", err)
	}
	if !reflect.DeepEqual(rbac.Modules(), beforeModules) || !reflect.DeepEqual(settings.Definitions(), beforeSettings) {
		t.Fatal("registries not rolled back after route registration failure")
	}
}
