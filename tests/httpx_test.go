package tests

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hezhengyue/go-web-base/platform/web/httpx"
)

type failingComponent struct{}

func (failingComponent) Render(context.Context, io.Writer) error { return errors.New("render failed") }

type trackingWriter struct {
	header http.Header
	codes  []int
	body   strings.Builder
}

func (w *trackingWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}
func (w *trackingWriter) WriteHeader(code int) { w.codes = append(w.codes, code) }
func (w *trackingWriter) Write(p []byte) (int, error) {
	if len(w.codes) == 0 {
		w.WriteHeader(http.StatusOK)
	}
	return w.body.Write(p)
}

func TestRenderFailureDoesNotCommit(t *testing.T) {
	rec := &trackingWriter{}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	if err := httpx.Render(rec, req, http.StatusOK, failingComponent{}); err == nil {
		t.Fatal("render error was swallowed")
	}
	if len(rec.codes) != 0 {
		t.Fatalf("status was committed before render succeeded: %v", rec.codes)
	}
	if rec.body.Len() != 0 {
		t.Fatalf("body was written before render succeeded: %q", rec.body.String())
	}
}

type okComponent string

func (c okComponent) Render(_ context.Context, w io.Writer) error {
	_, err := io.WriteString(w, string(c))
	return err
}

func TestRenderSuccessWritesStatusAndContentType(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	if err := httpx.Render(rec, req, http.StatusCreated, okComponent("<p>ok</p>")); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
		t.Fatalf("content type = %q", got)
	}
	if rec.Body.String() != "<p>ok</p>" {
		t.Fatalf("body = %q", rec.Body.String())
	}
}
