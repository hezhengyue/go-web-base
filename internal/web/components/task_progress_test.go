package components

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"goweb/internal/platform/jobs"
	"goweb/internal/web/static"
)

func TestTaskProgressRendersHookAttributes(t *testing.T) {
	var buf bytes.Buffer
	err := TaskProgress(TaskProgressData{
		Title:          "人员导入",
		TaskID:         "abc123",
		StateURL:       "/persons/import/jobs/abc123",
		Total:          100,
		Stats:          []jobs.Stat{{Key: "created", Label: "新增", Value: 3}},
		ReloadOnFinish: true,
		Hint:           "可以关闭页面，任务会继续执行",
	}).Render(context.Background(), &buf)
	if err != nil {
		t.Fatal(err)
	}
	html := buf.String()
	for _, want := range []string{
		`data-task-progress="1"`,
		`data-task-id="abc123"`,
		`data-state-url="/persons/import/jobs/abc123"`,
		`data-task-total="100"`,
		`data-task-reload-on-finish`,
		`data-task-fill="1"`,
		"人员导入",
		"新增",
		"可以关闭页面",
		"进行中",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("rendered html missing %q\n%s", want, html)
		}
	}
}

func TestTaskProgressOmitsEmptyStats(t *testing.T) {
	var buf bytes.Buffer
	if err := TaskProgress(TaskProgressData{Title: "导入", TaskID: "x", StateURL: "/x"}).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), `data-task-stats hidden`) {
		t.Fatalf("empty stats should render hidden list: %s", buf.String())
	}
	if strings.Contains(buf.String(), `data-task-reload-on-finish`) {
		t.Fatalf("reload flag must be opt-in: %s", buf.String())
	}
}

// total<=0 表示总量未知：首屏不画进度条和百分比，只留已处理数量。
func TestTaskProgressHidesBarWhenTotalUnknown(t *testing.T) {
	var buf bytes.Buffer
	if err := TaskProgress(TaskProgressData{Title: "全量重建", TaskID: "t0", StateURL: "/jobs/t0"}).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	html := buf.String()
	if !strings.Contains(html, `aria-label="任务进度" hidden`) {
		t.Fatalf("bar should be hidden when total is 0:\n%s", html)
	}
	if !strings.Contains(html, `data-task-percent hidden`) {
		t.Fatalf("percent should be hidden when total is 0:\n%s", html)
	}
	if !strings.Contains(html, `data-task-count>已处理 0<`) {
		t.Fatalf("count should show handled only:\n%s", html)
	}
}

func TestTaskProgressShowsBarWhenTotalKnown(t *testing.T) {
	var buf bytes.Buffer
	if err := TaskProgress(TaskProgressData{Title: "人员导入", TaskID: "t1", StateURL: "/jobs/t1", Total: 100}).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	html := buf.String()
	if strings.Contains(html, `aria-label="任务进度" hidden`) {
		t.Fatalf("bar should be visible when total is known:\n%s", html)
	}
	if !strings.Contains(html, `0 / 100`) {
		t.Fatalf("count should show done / total:\n%s", html)
	}
}

// 组件的轮询脚本必须真的打进二进制，否则页面只有一个不会更新的进度条。
// 首屏就要反映已完成/失败：没有 JS 或脚本加载慢时，不能先显示
// 「进行中 0 / 6」再等轮询纠正。
func TestTaskProgressRendersInitialCompletedState(t *testing.T) {
	var buf bytes.Buffer
	if err := TaskProgress(TaskProgressData{
		Title: "导入", TaskID: "done", StateURL: "/jobs/done",
		Total: 6, Done: 6, Status: "succeeded",
	}).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	html := buf.String()
	for _, want := range []string{"已完成", "6 / 6", `aria-valuenow="100"`, "100%", "task-status-succeeded"} {
		if !strings.Contains(html, want) {
			t.Fatalf("missing %q in initial completed render:\n%s", want, html)
		}
	}
	if strings.Contains(html, ">进行中<") {
		t.Fatalf("completed task rendered as running:\n%s", html)
	}
}

func TestTaskProgressRendersInitialFailedState(t *testing.T) {
	var buf bytes.Buffer
	if err := TaskProgress(TaskProgressData{
		Title: "导入", TaskID: "bad", StateURL: "/jobs/bad",
		Total: 6, Done: 2, Status: "failed",
	}).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	html := buf.String()
	for _, want := range []string{"失败", "2 / 6", `aria-valuenow="33"`, "task-status-failed"} {
		if !strings.Contains(html, want) {
			t.Fatalf("missing %q in initial failed render:\n%s", want, html)
		}
	}
}

func TestTaskProgressScriptIsEmbedded(t *testing.T) {
	data, err := static.FS.ReadFile("task-progress.js")
	if err != nil {
		t.Fatalf("task-progress.js not embedded: %v", err)
	}
	if !bytes.Contains(data, []byte("data-task-progress")) {
		t.Fatal("script does not target the component hook")
	}
	url := static.Asset("task-progress.js")
	if !strings.HasPrefix(url, "/static/task-progress.js?v=") {
		t.Fatalf("asset url = %q, want fingerprinted path", url)
	}
}

// htmx 会局部替换 DOM，脚本必须能重新接手新卡片并在卸载时清理轮询。
func TestTaskProgressScriptSupportsHtmxLifecycle(t *testing.T) {
	data, err := static.FS.ReadFile("task-progress.js")
	if err != nil {
		t.Fatal(err)
	}
	script := string(data)
	for _, want := range []string{
		"window.TaskProgress",
		"init(document)",
		"htmx:afterSwap",
		"htmx:beforeCleanupElement",
		"runtimes.has(root)",
		"clearTimeout",
		"已处理 ",
		"bar.hidden = !known",
		"pct.hidden = !known",
		"data-task-reload-on-finish",
		`initialStatus === "running"`,
		"window.location.reload()",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("task-progress.js missing %q", want)
		}
	}
}

// 会话过期时状态接口可能 401、403/404，或被 302 到登录页拿到 200 HTML。
// 这几种都必须停止轮询并显示失效提示，而不是无限重试。
func TestTaskProgressScriptHandlesSessionExpiry(t *testing.T) {
	data, err := static.FS.ReadFile("task-progress.js")
	if err != nil {
		t.Fatal(err)
	}
	script := string(data)
	for _, want := range []string{
		"res.status === 401",
		"redirectedToLogin",
		"res.redirected",
		"\\/login\\/?$",
		"登录状态已失效",
		"application/json",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("task-progress.js missing %q", want)
		}
	}
	// 401 分支必须先于 !res.ok 的通用重试分支，否则会被当成网络抖动。
	if strings.Index(script, "res.status === 401") > strings.Index(script, "if (!res.ok) throw") {
		t.Fatal("expiry branch must run before the retry branch")
	}
}

// 错误数量必须区分「后端总数 / 已保存明细 / 页面展示」，且不能承诺
// 去一个不存在的完整错误页面查看。
func TestTaskProgressScriptReportsErrorCountsHonestly(t *testing.T) {
	data, err := static.FS.ReadFile("task-progress.js")
	if err != nil {
		t.Fatal(err)
	}
	script := string(data)
	for _, want := range []string{
		"const total = Number(data.error_total || errors.length || 0)",
		"const saved = errors.length",
		"const shown = Math.min(saved, MAX_ERROR_ROWS)",
		"共 ${total} 条，显示前 ${shown} 条",
		"已保存明细未展示",
		"仅计数、未保留明细",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("task-progress.js missing %q", want)
		}
	}
	if strings.Contains(script, "查看完整记录") {
		t.Fatal("script still promises a full error page that does not exist")
	}
}

// 组件必须始终渲染失效提示容器，脚本才有地方显示"登录已失效/任务已过期"。
func TestTaskProgressRendersExpiredHint(t *testing.T) {
	var buf bytes.Buffer
	if err := TaskProgress(TaskProgressData{Title: "导入", TaskID: "x", StateURL: "/x"}).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "data-task-expired") {
		t.Fatalf("missing expired hint: %s", buf.String())
	}
}
