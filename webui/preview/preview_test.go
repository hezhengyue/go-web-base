package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hezhengyue/go-web-base/webui/static"
)

func previewRequest(t *testing.T, method, target string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, nil)
	rec := httptest.NewRecorder()
	newPreviewMux().ServeHTTP(rec, req)
	return rec
}

func TestPreviewPageUsesPublicComponents(t *testing.T) {
	rec := previewRequest(t, http.MethodGet, "/")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / = %d", rec.Code)
	}
	html := rec.Body.String()
	for _, want := range []string{
		`id="preview-table"`, `data-ui-table="preview-table"`,
		`data-ui-batch-form="preview-batch"`, `data-ui-batch-row="preview-batch"`, `data-ui-batch-all="preview-batch"`,
		`ui-batch-actions`, `value="enable"`, `value="disable"`, `value="delete"`,
		`ui-list-footer`, `data-ui-list-footer`, `data-ui-page-size`,
		`ui-pagination`, `ui-pagination-size`, `ui-pagination-jump`, `data-ui-list-toolbar`, `data-ui-list-search="preview-table"`,
		`id="preview-dialog"`, `data-dialog-open="preview-dialog"`, `data-dialog-close`,
		`data-task-progress="1"`, `data-state-url="/preview/task-state"`,
		`ui-import-page`, `class="ui-form-layout"`, `class="ui-empty-state"`, `class="ui-loading`, `data-toast`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("preview missing %q", want)
		}
	}
	for _, style := range static.Styles() {
		if n := strings.Count(html, style.Href); n != 1 {
			t.Errorf("public style %s in preview %d times, want 1", style.Href, n)
		}
	}
	for _, script := range static.Scripts() {
		if n := strings.Count(html, script.Src); n != 1 {
			t.Errorf("public script %s in preview %d times, want 1", script.Src, n)
		}
	}
	if strings.Contains(html, "{ row.ID }") {
		t.Errorf("preview still has unrendered template expression")
	}
	if strings.Contains(html, `href="/static/`) || strings.Contains(html, `src="/static/`) {
		t.Errorf("preview references legacy /static/")
	}
}

func TestPreviewReadonlyHidesCheckboxColumn(t *testing.T) {
	rec := previewRequest(t, http.MethodGet, "/?readonly=1")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /?readonly=1 = %d", rec.Code)
	}
	html := rec.Body.String()
	if strings.Contains(html, `data-ui-batch-row="preview-batch"`) || strings.Contains(html, `data-ui-batch-form="preview-batch"`) {
		t.Errorf("readonly preview should not render batch checkbox or batch form")
	}
	if !strings.Contains(html, "只读列：7 列") {
		t.Errorf("readonly preview missing column-count indicator")
	}
	if strings.Contains(html, `colspan="8"`) {
		t.Errorf("readonly preview should not retain write-mode colspan")
	}
}

func TestPreviewStaticAndFallback(t *testing.T) {
	rec := previewRequest(t, http.MethodGet, static.Asset("css/components.css"))
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
		t.Errorf("versioned css: status=%d cache=%q", rec.Code, rec.Header().Get("Cache-Control"))
	}
	if rec := previewRequest(t, http.MethodPost, "/webui/static/css/components.css"); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST static = %d, want 405", rec.Code)
	}
	if rec := previewRequest(t, http.MethodGet, "/go.mod"); rec.Code != http.StatusNotFound {
		t.Errorf("GET /go.mod = %d, want 404", rec.Code)
	}
	if rec := previewRequest(t, http.MethodGet, "/not-found"); rec.Code != http.StatusNotFound {
		t.Errorf("GET /not-found = %d, want 404", rec.Code)
	}
}

func TestPreviewTaskStateUnifiedJSON(t *testing.T) {
	previewTaskStep.Store(0)
	wantStatus := []string{"running", "running", "running", "succeeded"}
	for i, want := range wantStatus {
		rec := previewRequest(t, http.MethodGet, "/preview/task-state")
		if rec.Code != http.StatusOK {
			t.Fatalf("task-state[%d] status = %d", i, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
			t.Errorf("task-state content-type = %q", ct)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
			t.Errorf("task-state cache-control = %q", cc)
		}
		var payload map[string]json.RawMessage
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("task-state[%d] invalid JSON: %v", i, err)
		}
		for _, key := range []string{"status", "total", "done", "stats", "errors", "error_total"} {
			if _, ok := payload[key]; !ok {
				t.Errorf("task-state missing key %s", key)
			}
		}
		var status string
		_ = json.Unmarshal(payload["status"], &status)
		if status != want {
			t.Errorf("task-state[%d] status = %q, want %q", i, status, want)
		}
		if string(payload["stats"]) == "null" || string(payload["errors"]) == "null" {
			t.Errorf("task-state[%d] arrays must serialize as []", i)
		}
	}
	var final struct {
		Status     string `json:"status"`
		Done       int    `json:"done"`
		Total      int    `json:"total"`
		ErrorTotal int    `json:"error_total"`
		Errors     []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	rec := previewRequest(t, http.MethodGet, "/preview/task-state")
	_ = json.Unmarshal(rec.Body.Bytes(), &final)
	if final.Status != "succeeded" || final.Done != 5 || final.Total != 5 || final.ErrorTotal != 1 || len(final.Errors) != 1 {
		t.Errorf("unexpected completed snapshot: %+v", final)
	}
}

func TestPreviewExportAndPostRedirect(t *testing.T) {
	rec := previewRequest(t, http.MethodGet, "/preview/export?format=csv")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "text/csv") {
		t.Errorf("export: status=%d type=%q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if !strings.Contains(rec.Body.String(), "核心交换机") {
		t.Errorf("export missing preview rows")
	}
	rec = previewRequest(t, http.MethodPost, "/preview/batch")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/?toast=1" {
		t.Errorf("batch redirect: status=%d location=%q", rec.Code, rec.Header().Get("Location"))
	}
}
