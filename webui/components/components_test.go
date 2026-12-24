package components

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"

	templpkg "github.com/a-h/templ"
)

func rawComponent(s string) templpkg.Component {
	return templpkg.ComponentFunc(func(_ context.Context, w io.Writer) error {
		_, err := io.WriteString(w, s)
		return err
	})
}

func render(t *testing.T, c templpkg.Component) string {
	t.Helper()
	var b strings.Builder
	if err := c.Render(context.Background(), &b); err != nil {
		t.Fatalf("render: %v", err)
	}
	return b.String()
}

func TestDataTableEmptyUsesExplicitColumnCount(t *testing.T) {
	for _, tc := range []struct {
		cols int
		want string
	}{
		{8, `colspan="8"`},
		{7, `colspan="7"`},
		{0, `colspan="1"`},
		{-3, `colspan="1"`},
	} {
		html := render(t, DataTable(DataTableProps{
			ID:           "tbl",
			ColumnCount:  tc.cols,
			Head:         rawComponent(`<tr><th>A</th></tr>`),
			Rows:         rawComponent(`<tr><td>row</td></tr>`),
			Empty:        true,
			EmptyContent: EmptyState(EmptyStateProps{Title: "没有数据", Compact: true}),
		}))
		if !strings.Contains(html, tc.want) {
			t.Errorf("ColumnCount=%d: output missing %s: %s", tc.cols, tc.want, html)
		}
		if strings.Contains(html, "<td>row</td>") {
			t.Errorf("ColumnCount=%d: empty table should not render rows", tc.cols)
		}
		if !strings.Contains(html, "没有数据") {
			t.Errorf("ColumnCount=%d: empty content missing", tc.cols)
		}
	}
}

func TestDataTableNonEmptyRendersHeadRowsFooter(t *testing.T) {
	html := render(t, DataTable(DataTableProps{
		ID:          "tbl",
		ColumnCount: 8,
		Head:        rawComponent(`<tr><th>H</th></tr>`),
		Rows:        rawComponent(`<tr data-ui-row><td>R</td></tr>`),
		Footer:      rawComponent(`<tr class="ui-batch-row"><td colspan="7">F</td></tr>`),
	}))
	if !strings.Contains(html, `<thead>`) || !strings.Contains(html, `<tbody>`) || !strings.Contains(html, `<tfoot>`) {
		t.Errorf("table skeleton missing: %s", html)
	}
	if !strings.Contains(html, `data-ui-table="tbl"`) || !strings.Contains(html, `data-ui-table-id="tbl"`) {
		t.Errorf("table scope attributes missing")
	}
	if strings.Contains(html, "ui-empty-row") {
		t.Errorf("non-empty table should not render empty row")
	}
	if !strings.Contains(html, `colspan="7"`) {
		t.Errorf("footer colspan should be preserved")
	}
}

func TestBatchSelectContract(t *testing.T) {
	html := render(t, templpkg.Join(
		BatchSelectAll(BatchSelectAllProps{For: "scope", Label: "全选本页", ShowLabel: true}),
		RowSelect(RowSelectProps{For: "scope", Name: "ids", Value: "1", Label: "行一"}),
		RowSelect(RowSelectProps{For: "scope", Name: "ids", Value: "2", Label: "行二", Disabled: true}),
		BatchSelect(BatchSelectProps{
			ID: "scope", Action: "/batch", CSRFName: "_csrf", CSRFValue: "tok",
			Hidden: []HiddenInput{{Name: "kind", Value: "demo"}},
			Unit:   "行", SubmitLabel: "批量处理", Confirm: "处理 {count} 行？", Tone: ToneDanger,
		}),
	))
	for _, want := range []string{
		`data-ui-batch-all="scope"`, `data-ui-batch-row="scope"`, `form="scope"`,
		`data-ui-batch-form="scope"`, `data-ui-batch-unit="行"`, `data-ui-batch-confirm="处理 {count} 行？"`,
		`data-ui-batch-tone="danger"`, `name="_csrf" value="tok"`, `name="kind" value="demo"`,
		`data-ui-batch-submit disabled`, `已选 0 行`, `disabled data-ui-batch-row="scope"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("batch output missing %q: %s", want, html)
		}
	}

	actions := render(t, BatchSelect(BatchSelectProps{
		ID: "scope", Action: "/batch", Unit: "条", Fixed: true,
		Actions: []BatchAction{
			{Label: "启用", Value: "enable"},
			{Label: "停用", Value: "disable"},
			{Label: "删除", Value: "delete", Tone: ToneDanger, Confirm: "删除 {count} 条？"},
		},
	}))
	for _, want := range []string{
		`ui-batch-form--fixed`, `ui-batch-bar--fixed`, `ui-batch-actions`, `name="batch_action"`,
		`value="enable"`, `value="disable"`, `value="delete"`, `data-ui-batch-action-confirm="删除 {count} 条？"`,
		`data-ui-batch-action-tone="danger"`, `已选 0 条`,
	} {
		if !strings.Contains(actions, want) {
			t.Errorf("batch actions missing %q: %s", want, actions)
		}
	}
}

func TestPaginationWindowAndURL(t *testing.T) {
	links := PaginationWindow(3, 5)
	var labels []string
	for _, l := range links {
		labels = append(labels, l.Label)
	}
	if got := strings.Join(labels, ","); got != "上一页,1,2,3,4,5,下一页" {
		t.Errorf("page 3/5 window = %s", got)
	}
	if !links[3].Current {
		t.Errorf("page 3 should be current")
	}

	wide := PaginationWindow(10, 20)
	foundEllipsis := false
	for _, l := range wide {
		if l.Ellipsis {
			foundEllipsis = true
		}
	}
	if !foundEllipsis {
		t.Errorf("page 10/20 should contain ellipsis")
	}
	if wide[0].Label != "上一页" || wide[len(wide)-1].Label != "下一页" {
		t.Errorf("prev/next missing")
	}

	url := PageURL("/users", map[string][]string{"q": {"张"}, "page_size": {"20"}}, 4)
	if !strings.Contains(url, "/users?") || !strings.Contains(url, "page=4") || !strings.Contains(url, "page_size=20") {
		t.Errorf("PageURL = %q", url)
	}
	if ParsePage("", 5) != 1 || ParsePage("0", 5) != 1 || ParsePage("9", 5) != 5 || ParsePage("3", 5) != 3 {
		t.Errorf("ParsePage clamping failed")
	}

	html := render(t, Pagination(PaginationProps{Action: "/users", Query: map[string][]string{"q": {"张"}}, Page: 2, TotalPages: 3}))
	if !strings.Contains(html, `aria-current="page"`) || !strings.Contains(html, "q=%E5%BC%A0") || !strings.Contains(html, "page=3") {
		t.Errorf("pagination output missing active page or query preservation: %s", html)
	}
}

func TestPaginationAlwaysShowsSummaryPageSizeAndJump(t *testing.T) {
	html := render(t, Pagination(PaginationProps{
		Action: "/users",
		Query:  map[string][]string{"q": {"张"}, "page_size": {"10"}},
		Page:   1, TotalPages: 3, Total: 25, PageSize: 10,
	}))
	for _, want := range []string{
		`共 <strong>25</strong> 条`, `name="page_size"`, `data-ui-page-size`,
		`<option value="10" selected>10 条/页</option>`,
		`aria-label="下一页"`, `前往`, `value="1"`, `max="3"`, `q=%E5%BC%A0`, `name="page_size" value="10"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("pagination missing %q: %s", want, html)
		}
	}

	empty := render(t, Pagination(PaginationProps{Action: "/users", Page: 1, TotalPages: 1}))
	if !strings.Contains(empty, "共 <strong>0</strong> 条") || !strings.Contains(empty, `aria-label="下一页"`) || !strings.Contains(empty, `aria-disabled="true"`) {
		t.Errorf("empty pagination should stay visible with disabled nav: %s", empty)
	}
}

func TestTaskSnapshotNormalizesNilSlicesAndPartialFailure(t *testing.T) {
	raw, err := json.Marshal(Normalize(TaskSnapshot{Status: "succeeded", Total: 5, Done: 5, ErrorTotal: 1}))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if strings.Contains(text, "null") {
		t.Errorf("normalized JSON contains null: %s", text)
	}
	if !strings.Contains(text, `"stats":[]`) || !strings.Contains(text, `"errors":[]`) {
		t.Errorf("normalized JSON missing empty arrays: %s", text)
	}

	partial := render(t, TaskProgress(TaskProgressProps{
		Title: "导入", TaskID: "job-1", StateURL: "/jobs/1",
		Initial: TaskSnapshot{Status: "succeeded", Total: 5, Done: 5, ErrorTotal: 2, Errors: []TaskError{{Line: 2, Message: "bad"}}},
	}))
	if !strings.Contains(partial, "已完成 · 部分失败") || !strings.Contains(partial, "task-status-partial") {
		t.Errorf("partial failure label missing: %s", partial)
	}
	for _, tc := range []struct {
		status string
		total  int
		done   int
		want   string
	}{
		{"running", 10, 3, "进行中"},
		{"succeeded", 10, 10, "已完成"},
		{"failed", 10, 4, "失败"},
	} {
		html := render(t, TaskProgress(TaskProgressProps{Title: "任务", TaskID: "id", StateURL: "/state", Initial: TaskSnapshot{Status: tc.status, Total: tc.total, Done: tc.done}}))
		if !strings.Contains(html, tc.want) {
			t.Errorf("status %s missing label %q", tc.status, tc.want)
		}
	}
	if got := render(t, TaskProgress(TaskProgressProps{Initial: TaskSnapshot{Status: "unknown"}})); !strings.Contains(got, "进行中") {
		t.Errorf("unknown status should render running fallback")
	}
}

func TestFilterBarResetTitleAndPageSize(t *testing.T) {
	html := render(t, FilterBar(FilterBarProps{
		Action: "/audit", Fields: PageSize(PageSizeProps{Name: "page_size", Value: 20, Options: []int{10, 20, 50}, Label: "每页"}),
		ResetHref: "/audit", ResetLabel: "重置", ResetTitle: "清除全部筛选", SubmitLabel: "筛选",
	}))
	if !strings.Contains(html, `title="清除全部筛选"`) || !strings.Contains(html, `data-ui-page-size`) || !strings.Contains(html, `value="20" selected`) {
		t.Errorf("filter bar missing reset title or page size: %s", html)
	}
}

func TestFilterBarLeftToolbar(t *testing.T) {
	html := render(t, FilterBar(FilterBarProps{
		Action: "/admin/users",
		Left:   rawComponent(`<a href="/new">新建</a>`),
		Fields: rawComponent(`<input type="search" name="q"/>`),
	}))
	if !strings.Contains(html, `class="ui-toolbar"`) || !strings.Contains(html, `class="ui-toolbar-left"`) || !strings.Contains(html, `class="ui-toolbar-right ui-filter-bar"`) {
		t.Errorf("left toolbar structure missing: %s", html)
	}
	if strings.Index(html, `新建`) > strings.Index(html, `name="q"`) {
		t.Errorf("left actions should render before filter fields: %s", html)
	}
	if strings.Contains(html, `type="submit"`) {
		t.Errorf("empty SubmitLabel should not render submit button: %s", html)
	}
}

func TestExportActionDoesNotMutateQueryAndUsesLabel(t *testing.T) {
	query := map[string][]string{"q": {"abc"}, "page": {"2"}, "page_size": {"20"}}
	html := render(t, ExportAction(ExportActionProps{BasePath: "/admin/users/export", Query: query, Label: "导出用户", Disabled: true}))
	if !strings.Contains(html, `>导出用户</span>`) {
		t.Errorf("disabled export should use custom label: %s", html)
	}
	if len(query) != 3 || query["page"][0] != "2" || query["page_size"][0] != "20" {
		t.Fatalf("ExportAction mutated caller query: %#v", query)
	}
	html = render(t, ExportAction(ExportActionProps{BasePath: "/admin/users/export", Query: query, Label: "导出用户"}))
	if !strings.Contains(html, `q=abc`) || strings.Contains(html, `page=`) {
		t.Errorf("export URL should keep q and strip page params: %s", html)
	}
	if len(query["q"]) != 1 || query["q"][0] != "abc" {
		t.Fatalf("ExportAction mutated caller query: %#v", query)
	}
}

// 未显式提供 ColumnCount 时按 1 兜底，避免产生非法 colspan；列数契约由调用方显式传入。
func TestDataTableColumnCountFallback(t *testing.T) {
	html := render(t, DataTable(DataTableProps{
		ID:    "tbl",
		Head:  rawComponent(`<tr><th>A</th><th>B</th><th>C</th></tr>`),
		Empty: true,
	}))
	if !strings.Contains(html, `colspan="1"`) {
		t.Errorf("missing fallback colspan in %s", html)
	}
}
