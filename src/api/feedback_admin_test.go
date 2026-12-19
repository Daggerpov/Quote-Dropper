package main

import (
	"bytes"
	"encoding/json"
	"html/template"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
)

func newFeedbackAdminRouter(t *testing.T) (*gin.Engine, sqlmock.Sqlmock) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	t.Setenv("ADMIN_USERNAME", "admin")
	t.Setenv("ADMIN_PASSWORD", "pw")
	r := gin.New()
	AdminRoutes(r, db)
	return r, mock
}

func adminRequest(r *gin.Engine, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	req.SetBasicAuth("admin", "pw")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

var feedbackColumns = []string{"id", "type", "name", "content", "image_path", "created_at", "status", "resolved_at", "resolution_note", "archived_at"}

func TestViewFeedbackFiltersByStatus(t *testing.T) {
	r, mock := newFeedbackAdminRouter(t)
	now := time.Now()
	mock.ExpectQuery(`FROM feedback WHERE status = 'open' AND archived_at IS NULL ORDER BY`).
		WillReturnRows(sqlmock.NewRows(feedbackColumns).AddRow(3, "bug", nil, "Crash", nil, now, "open", nil, nil, nil))

	w := adminRequest(r, http.MethodGet, "/admin/feedback?status=open", "")
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	var items []map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &items)
	if len(items) != 1 || items[0]["status"] != "open" || items[0]["resolved_at"] != nil || items[0]["resolution_note"] != nil || items[0]["image_path"] != "" {
		t.Fatalf("unexpected items: %v", items)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestViewFeedbackDefaultsToAll(t *testing.T) {
	r, mock := newFeedbackAdminRouter(t)
	now := time.Now()
	mock.ExpectQuery(`FROM feedback WHERE archived_at IS NULL ORDER BY created_at DESC`).
		WillReturnRows(sqlmock.NewRows(feedbackColumns).
			AddRow(2, "general", "Sam", "Nice", "uploads/a.png", now, "resolved", now, "no action needed", nil).
			AddRow(1, "general", nil, "Hi", "", now, "open", nil, nil, nil))

	w := adminRequest(r, http.MethodGet, "/admin/feedback", "")
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	var items []map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &items)
	if len(items) != 2 || items[0]["resolution_note"] != "no action needed" || items[0]["resolved_at"] == nil {
		t.Fatalf("unexpected items: %v", items)
	}
}

func TestViewFeedbackRejectsUnknownStatus(t *testing.T) {
	r, _ := newFeedbackAdminRouter(t)
	if w := adminRequest(r, http.MethodGet, "/admin/feedback?status=bogus", ""); w.Code != http.StatusBadRequest {
		t.Fatalf("status %d", w.Code)
	}
}

func TestResolveFeedbackWithNote(t *testing.T) {
	r, mock := newFeedbackAdminRouter(t)
	mock.ExpectExec(`UPDATE feedback SET status = 'resolved', resolved_at = NOW\(\), resolution_note = \$2 WHERE id = \$1`).
		WithArgs(5, "Fixed in 6.3").
		WillReturnResult(sqlmock.NewResult(0, 1))

	w := adminRequest(r, http.MethodPost, "/admin/feedback/5/resolve", `{"note":"  Fixed in 6.3 "}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"resolved"`) {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestResolveFeedbackWithoutBodyStoresNullNote(t *testing.T) {
	r, mock := newFeedbackAdminRouter(t)
	mock.ExpectExec(`UPDATE feedback SET status = 'resolved'`).
		WithArgs(5, nil).
		WillReturnResult(sqlmock.NewResult(0, 1))

	if w := adminRequest(r, http.MethodPost, "/admin/feedback/5/resolve", ""); w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestResolveFeedbackNotFoundAndBadInput(t *testing.T) {
	r, mock := newFeedbackAdminRouter(t)
	mock.ExpectExec(`UPDATE feedback SET status = 'resolved'`).WillReturnResult(sqlmock.NewResult(0, 0))
	if w := adminRequest(r, http.MethodPost, "/admin/feedback/99/resolve", `{}`); w.Code != http.StatusNotFound {
		t.Fatalf("missing id: status %d", w.Code)
	}
	if w := adminRequest(r, http.MethodPost, "/admin/feedback/abc/resolve", `{}`); w.Code != http.StatusBadRequest {
		t.Fatalf("bad id: status %d", w.Code)
	}
	if w := adminRequest(r, http.MethodPost, "/admin/feedback/1/resolve", `not json`); w.Code != http.StatusBadRequest {
		t.Fatalf("bad body: status %d", w.Code)
	}
}

func TestReopenFeedback(t *testing.T) {
	r, mock := newFeedbackAdminRouter(t)
	mock.ExpectExec(`UPDATE feedback SET status = 'open', resolved_at = NULL, resolution_note = NULL WHERE id = \$1`).
		WithArgs(5).
		WillReturnResult(sqlmock.NewResult(0, 1))
	if w := adminRequest(r, http.MethodPost, "/admin/feedback/5/reopen", ""); w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestResolveRequiresAuth(t *testing.T) {
	r, _ := newFeedbackAdminRouter(t)
	req := httptest.NewRequest(http.MethodPost, "/admin/feedback/5/resolve", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status %d", w.Code)
	}
}

func TestMigration007AddsFeedbackResolutionColumns(t *testing.T) {
	var found bool
	for _, m := range getMigrations() {
		if m.ID == 7 {
			found = m.Name == "007_add_resolution_to_feedback" &&
				strings.Contains(m.SQL, "status VARCHAR(12) NOT NULL DEFAULT 'open'") &&
				strings.Contains(m.SQL, "resolved_at TIMESTAMP NULL") &&
				strings.Contains(m.SQL, "resolution_note TEXT NULL")
		}
	}
	if !found {
		t.Fatal("migration 007 missing or wrong")
	}
}

func TestAdminTemplateRendersFeedbackControls(t *testing.T) {
	// isAuthorValid is a custom template func, so stub it for the parse.
	tmpl, err := template.New("").Funcs(template.FuncMap{"isAuthorValid": func(string) bool { return true }}).
		ParseGlob("templates/*.tmpl")
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := tmpl.ExecuteTemplate(&out, "admin.html.tmpl", gin.H{"quotes": []quote{}}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"resolveFeedback(", "reopenFeedback(", "archiveFeedback(", `value="archived"`, "feedback-status-filter", "/admin/feedback?status="} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("admin page missing %q", want)
		}
	}
}

func TestViewFeedbackArchivedFilterAndField(t *testing.T) {
	r, mock := newFeedbackAdminRouter(t)
	now := time.Now()
	mock.ExpectQuery(`FROM feedback WHERE archived_at IS NOT NULL ORDER BY`).
		WillReturnRows(sqlmock.NewRows(feedbackColumns).AddRow(4, "bug", nil, "Old", nil, now, "resolved", now, nil, now))
	w := adminRequest(r, http.MethodGet, "/admin/feedback?status=archived", "")
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	var items []map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &items)
	if len(items) != 1 || items[0]["archived_at"] == nil || items[0]["status"] != "resolved" {
		t.Fatalf("unexpected items: %v", items)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestArchiveAndUnarchiveFeedback(t *testing.T) {
	r, mock := newFeedbackAdminRouter(t)
	mock.ExpectExec(`UPDATE feedback SET archived_at = COALESCE\(archived_at, NOW\(\)\) WHERE id = \$1`).
		WithArgs(5).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE feedback SET archived_at = NULL WHERE id = \$1`).
		WithArgs(5).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE feedback SET archived_at = NULL`).WillReturnResult(sqlmock.NewResult(0, 0))
	if w := adminRequest(r, http.MethodPost, "/admin/feedback/5/archive", ""); w.Code != http.StatusOK {
		t.Fatalf("archive: status %d: %s", w.Code, w.Body)
	}
	if w := adminRequest(r, http.MethodPost, "/admin/feedback/5/unarchive", ""); w.Code != http.StatusOK {
		t.Fatalf("unarchive: status %d: %s", w.Code, w.Body)
	}
	if w := adminRequest(r, http.MethodPost, "/admin/feedback/99/unarchive", ""); w.Code != http.StatusNotFound {
		t.Fatalf("missing id: status %d", w.Code)
	}
	if w := adminRequest(r, http.MethodPost, "/admin/feedback/abc/archive", ""); w.Code != http.StatusBadRequest {
		t.Fatalf("bad id: status %d", w.Code)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestArchiveRequiresAuth(t *testing.T) {
	r, _ := newFeedbackAdminRouter(t)
	req := httptest.NewRequest(http.MethodPost, "/admin/feedback/5/archive", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status %d", w.Code)
	}
}
