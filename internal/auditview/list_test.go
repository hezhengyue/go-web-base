package auditview

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

// 审计页工具栏按「筛选 / 默认 / 导出」排列，导出按钮不再写 CSV 后缀。
func TestListToolbarOrder(t *testing.T) {
	var buf bytes.Buffer
	if err := List(nil, nil, "", "", "", "", "", 1, 1, 0).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	body := buf.String()
	if strings.Contains(body, ">导出 CSV</a>") {
		t.Fatal("export button should be labelled 导出")
	}
	filter := strings.Index(body, ">筛选")
	reset := strings.Index(body, ">默认")
	export := strings.Index(body, ">导出")
	if filter < 0 || reset < 0 || export < 0 {
		t.Fatalf("toolbar is missing an action: filter=%d reset=%d export=%d", filter, reset, export)
	}
	if !(filter < reset && reset < export) {
		t.Fatalf("toolbar order filter=%d reset=%d export=%d, want 筛选 → 默认 → 导出", filter, reset, export)
	}
}
