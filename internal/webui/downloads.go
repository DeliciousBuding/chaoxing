package webui

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/DeliciousBuding/chaoxing/internal/upstream"
)

type MaterialDownloadSource func(ctx context.Context, account string, req upstream.DownloadMaterialRequest) (upstream.DownloadMaterialResult, error)
type MaterialStreamSource func(ctx context.Context, account string, req upstream.DownloadMaterialRequest, onHeaders func(filename string, sizeBytes int64), dst io.Writer) (upstream.DownloadMaterialResult, error)
type ObjectDownloadSource func(ctx context.Context, account, objectID, filename string) (upstream.DownloadMaterialResult, error)

func (s *Server) registerDownloadRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/materials/download", s.heavyBounded(s.authenticated(s.downloadMaterialStream)))
	mux.Handle("GET /api/attachments/download", s.heavyBounded(s.authenticated(s.downloadAttachmentStream)))
	mux.Handle("GET /api/schedule/ics", s.heavyBounded(s.authenticated(s.downloadScheduleICS)))
}

func (s *Server) downloadMaterialStream(w http.ResponseWriter, r *http.Request) {
	account, ok := s.sessionAccount(r)
	if !ok {
		writeError(w, 401, "UNAUTHENTICATED", "login required")
		return
	}
	if s.cfg.MaterialStream == nil && s.cfg.MaterialDownload == nil {
		writeError(w, 404, "UNSUPPORTED", "material download unavailable")
		return
	}
	q := r.URL.Query()
	req := upstream.DownloadMaterialRequest{
		CourseID: strings.TrimSpace(q.Get("course_id")),
		ClassID:  strings.TrimSpace(q.Get("class_id")),
		CPI:      strings.TrimSpace(q.Get("cpi")),
		DataID:   strings.TrimSpace(q.Get("data_id")),
		Filename: strings.TrimSpace(q.Get("filename")),
	}
	if req.CourseID == "" || req.ClassID == "" || req.CPI == "" || req.DataID == "" {
		writeError(w, 400, "INVALID_ARGUMENT", "course_id, class_id, cpi and data_id are required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	if s.cfg.MaterialStream != nil {
		headersSent := false
		_, err := s.cfg.MaterialStream(ctx, account, req, func(filename string, sizeBytes int64) {
			headersSent = true
			writeAttachmentHeaders(w, filename, "application/octet-stream", sizeBytes)
		}, w)
		if err != nil && !headersSent {
			f := upstream.SafeFault(err)
			writeError(w, faultHTTPStatus(f.Code), f.Code, f.Message)
		}
		return
	}
	res, err := s.cfg.MaterialDownload(ctx, account, req)
	if err != nil {
		f := upstream.SafeFault(err)
		writeError(w, faultHTTPStatus(f.Code), f.Code, f.Message)
		return
	}
	writeAttachmentDownload(w, res.Filename, "application/octet-stream", res.Content)
}

func (s *Server) downloadAttachmentStream(w http.ResponseWriter, r *http.Request) {
	account, ok := s.sessionAccount(r)
	if !ok {
		writeError(w, 401, "UNAUTHENTICATED", "login required")
		return
	}
	if s.cfg.ObjectDownload == nil {
		writeError(w, 404, "UNSUPPORTED", "attachment download unavailable")
		return
	}
	q := r.URL.Query()
	objectID := strings.TrimSpace(q.Get("object_id"))
	filename := strings.TrimSpace(q.Get("filename"))
	if objectID == "" {
		writeError(w, 400, "INVALID_ARGUMENT", "object_id is required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	res, err := s.cfg.ObjectDownload(ctx, account, objectID, filename)
	if err != nil {
		f := upstream.SafeFault(err)
		writeError(w, faultHTTPStatus(f.Code), f.Code, f.Message)
		return
	}
	writeAttachmentDownload(w, res.Filename, "application/octet-stream", res.Content)
}

func (s *Server) downloadScheduleICS(w http.ResponseWriter, r *http.Request) {
	account, ok := s.sessionAccount(r)
	if !ok {
		writeError(w, 401, "UNAUTHENTICATED", "login required")
		return
	}
	if s.cfg.Execute == nil {
		writeError(w, 404, "UNSUPPORTED", "schedule export unavailable")
		return
	}
	args := map[string]any{}
	if r.URL.Query().Get("refresh") == "true" {
		args["refresh"] = true
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	raw, err := s.cfg.Execute(ctx, account, "export_schedule_ics", args)
	if err != nil {
		f := upstream.SafeFault(err)
		writeError(w, faultHTTPStatus(f.Code), f.Code, f.Message)
		return
	}
	m, _ := raw.(map[string]any)
	ics, _ := m["ics"].(string)
	filename, _ := m["filename"].(string)
	if ics == "" {
		writeError(w, 502, "UPSTREAM_SCHEMA", "empty ICS schedule")
		return
	}
	if filename == "" {
		filename = "schedule.ics"
	}
	writeAttachmentDownload(w, filename, "text/calendar; charset=utf-8", []byte(ics))
}

func writeAttachmentHeaders(w http.ResponseWriter, filename, contentType string, sizeBytes int64) {
	base := filepath.Base(strings.TrimSpace(filename))
	if base == "" || base == "." || base == ".." {
		base = "download.bin"
	}
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", `attachment; filename="download"; filename*=UTF-8''`+url.PathEscape(base))
	if sizeBytes > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(sizeBytes, 10))
	}
	w.WriteHeader(http.StatusOK)
}

func writeAttachmentDownload(w http.ResponseWriter, filename, contentType string, body []byte) {
	writeAttachmentHeaders(w, filename, contentType, int64(len(body)))
	_, _ = w.Write(body)
}

func faultHTTPStatus(code string) int {
	switch code {
	case "INVALID_ARGUMENT", "INVALID_URL":
		return http.StatusBadRequest
	case "AUTH_REQUIRED", "AUTH_COOLDOWN":
		return http.StatusUnauthorized
	case "COURSE_ACCESS":
		return http.StatusForbidden
	case "NOT_FOUND":
		return http.StatusNotFound
	case "RATE_LIMITED", "UPSTREAM_RATE_LIMITED":
		return http.StatusTooManyRequests
	case "RESPONSE_TOO_LARGE":
		return http.StatusRequestEntityTooLarge
	default:
		return http.StatusBadGateway
	}
}
