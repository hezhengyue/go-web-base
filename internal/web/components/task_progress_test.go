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
		Title:    "人员导入",
		TaskID:   "abc123",
		StateURL: "/persons/import/jobs/abc123",
		Total:    100,
		Stats:    []jobs.Stat{{Key: "created", Label: "新增", Value: 3}},
		Hint:     "可以关闭页面，任务会继续执行",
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
}

// 组件的轮询脚本必须真的打进二进制，否则页面只有一个不会更新的进度条。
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
