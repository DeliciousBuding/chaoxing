package webui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DeliciousBuding/chaoxing/internal/upstream"
)

func TestDownloadEndpointsRequireAuthAndStreamSafeHeaders(t *testing.T) {
	w := httptest.NewRecorder()
	writeAttachmentDownload(w, "../../实验指导书.docx", "application/octet-stream", []byte("hello"))
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d", w.Code)
	}
	cd := w.Header().Get("Content-Disposition")
	if !strings.Contains(cd, "attachment;") || strings.Contains(cd, "..") {
		t.Fatalf("unsafe Content-Disposition: %q", cd)
	}
	if w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing nosniff header")
	}

	s := &Server{
		cfg: Config{
			MaterialDownload: func(context.Context, string, upstream.DownloadMaterialRequest) (upstream.DownloadMaterialResult, error) {
				return upstream.DownloadMaterialResult{Filename: "ok.pdf", Content: []byte("pdf")}, nil
			},
		},
	}
	req := httptest.NewRequest("GET", "/api/materials/download?course_id=1&class_id=2&cpi=3&data_id=4", nil)
	rec := httptest.NewRecorder()
	s.downloadMaterialStream(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without session, got %d", rec.Code)
	}
}
