package settingsview

import (
	"strings"
	"testing"

	"github.com/hezhengyue/go-web-base/platform/media"
	"github.com/hezhengyue/go-web-base/platform/timeouts"
)

// 孤立协调器会破坏备份与品牌变更的一致性，缺依赖必须在构造期报错。
func TestNewRejectsMissingCoordinator(t *testing.T) {
	if _, err := New(nil, nil, nil, nil, "", nil); err == nil ||
		!strings.Contains(err.Error(), "media.Coordinator") {
		t.Fatalf("missing coordinator accepted: %v", err)
	}
	if _, err := New(nil, nil, nil, nil, "", media.NewCoordinator()); err != nil {
		t.Fatalf("shared coordinator rejected: %v", err)
	}
}

func TestMailTestBudgetShorterThanRoute(t *testing.T) {
	if mailTestTimeout != timeouts.MailTest || mailTestTimeout >= timeouts.MaxRoute {
		t.Fatalf("mailTestTimeout=%s must equal %s and stay below %s",
			mailTestTimeout, timeouts.MailTest, timeouts.MaxRoute)
	}
}
