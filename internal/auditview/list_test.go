package auditview

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

// 审计页工具栏与用户管理页统一：左侧导出，右侧空搜索框 + 筛选/显示列弹出按钮。
func TestListToolbarOrder(t *testing.T) {
	var buf bytes.Buffer
	if err := List(nil, nil, "", "", "", "", "", 1, 20, 1, 0).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	body := buf.String()
	if strings.Contains(body, ">导出 CSV</a>") {
		t.Fatal("export button should be labelled 导出")
	}
	export := strings.Index(body, ">导出")
	filter := strings.Index(body, ">筛选")
	columns := strings.Index(body, ">显示列")
	if export < 0 || filter < 0 || columns < 0 {
		t.Fatalf("toolbar is missing an action: export=%d filter=%d columns=%d", export, filter, columns)
	}
	if !(export < filter && filter < columns) {
		t.Fatalf("toolbar order export=%d filter=%d columns=%d, want 导出 → 筛选 → 显示列", export, filter, columns)
	}
	if !strings.Contains(body, `placeholder="搜索"`) {
		t.Fatal("search input should render the fixed placeholder 搜索")
	}
	for _, want := range []string{
		`data-ui-popover-trigger`, `id="audit-filter-panel"`, `id="audit-columns-panel"`,
		`data-ui-columns="audit-logs"`, `data-ui-column-toggle="event"`,
		`data-ui-list-search="audit-logs"`,
		`<th data-col="event">事件</th>`, `data-col="detail"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("audit list missing %q", want)
		}
	}
}
