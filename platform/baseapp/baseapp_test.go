package baseapp

import (
	"strings"
	"testing"

	"github.com/hezhengyue/go-web-base/platform/rbac"
	"github.com/hezhengyue/go-web-base/platform/security"
	"github.com/hezhengyue/go-web-base/platform/settings"
	"github.com/hezhengyue/go-web-base/platform/web/appnav"
)

func TestValidateOptionsRejectsInvalidAppIDAndDuplicateModules(t *testing.T) {
	if err := validateOptions(Options{AppID: "Bad ID"}); err == nil {
		t.Fatal("expected invalid AppID error")
	}
	err := validateOptions(Options{AppID: "network", Modules: []Module{{Name: "a"}, {Name: "a"}}})
	if err == nil || !strings.Contains(err.Error(), "重复") {
		t.Fatalf("duplicate module err = %v", err)
	}
}

func TestServiceMetadataIndependentProducts(t *testing.T) {
	net, err := ServiceMetadata(Options{AppID: "network", DisplayName: "Network"})
	if err != nil {
		t.Fatal(err)
	}
	face, err := ServiceMetadata(Options{AppID: "baidu-face", DisplayName: "Baidu Face"})
	if err != nil {
		t.Fatal(err)
	}
	if net.Name == face.Name || net.LinuxUser == face.LinuxUser {
		t.Fatalf("service identity collided: %+v vs %+v", net, face)
	}
	if net.Name != "network" || net.DisplayName != "Network" {
		t.Fatalf("unexpected network metadata: %+v", net)
	}
	if face.Name != "baidu-face" || face.LinuxUser != "baidu_face" {
		t.Fatalf("unexpected face metadata: %+v", face)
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
