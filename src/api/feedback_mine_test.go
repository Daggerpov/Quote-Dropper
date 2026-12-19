package main

import (
	"bytes"
	"database/sql/driver"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
)

const (
	tokA = "0123456789abcdef0123456789abcdef"
	tokB = "fedcba9876543210fedcba9876543210"
)

func newFeedbackRouter(t *testing.T) (*gin.Engine, sqlmock.Sqlmock) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	r := gin.New()
	SetupFeedbackRoutes(r, db)
	return r, mock
}

func postMine(r *gin.Engine, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/feedback/mine", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestSubmitFeedbackStoresAndReturnsToken(t *testing.T) {
	t.Setenv("MAIL_RELAY_URL", "")
	r, mock := newFeedbackRouter(t)
	var stored string
	mock.ExpectQuery(`INSERT INTO feedback \(type, name, content, image_path, client_token\)`).
		WithArgs("bug", "Sam", "It crashes", "", sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(12))

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("type", "bug")
	_ = mw.WriteField("name", "Sam")
	_ = mw.WriteField("content", "It crashes")
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/feedback", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	stored, _ = got["token"].(string)
	if got["success"] != true || got["id"] != float64(12) || !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(stored) {
		t.Fatalf("response = %s", w.Body)
	}
}

func TestSubmitFeedbackTokensAreUnique(t *testing.T) {
	a, _ := newClientToken()
	b, _ := newClientToken()
	if a == b || len(a) != 32 {
		t.Fatalf("tokens %q %q", a, b)
	}
}

func TestSubmitFeedbackWebFormStillWorks(t *testing.T) {
	t.Setenv("MAIL_RELAY_URL", "")
	r, mock := newFeedbackRouter(t)
	mock.ExpectQuery(`INSERT INTO feedback`).
		WithArgs("general", "", "Nice app", "", sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(3))
	req := httptest.NewRequest(http.MethodPost, "/submit-feedback", strings.NewReader("type=nonsense&content=Nice+app"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"success":true`) {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
}

func TestMyFeedbackReturnsOnlyMatchingTokensSanitized(t *testing.T) {
	r, mock := newFeedbackRouter(t)
	created := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	resolved := time.Date(2026, 12, 3, 9, 30, 0, 0, time.UTC)
	note := "Fixed the widget (https://github.com/x/y/pull/9). See https://example.com/a now"
	mock.ExpectQuery(`FROM feedback WHERE client_token IN \(\$1, \$2\) ORDER BY created_at DESC`).
		WithArgs(tokA, tokB).
		WillReturnRows(sqlmock.NewRows([]string{"id", "type", "content", "status", "resolution_note", "created_at", "resolved_at"}).
			AddRow(5, "bug", "Widget broken", "resolved", note, created, resolved).
			AddRow(4, "feature", "Add dark mode", "open", "stale note", created, nil))

	// Uppercase, duplicate, malformed and unknown-shaped tokens must not reach the query or change the result.
	w := postMine(r, `{"tokens":["`+strings.ToUpper(tokA)+`","`+tokA+`","`+tokB+`","nope","' OR 1=1 --"]}`)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	var items []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("items = %v", items)
	}
	first := items[0]
	if first["id"] != float64(5) || first["status"] != "resolved" || first["type"] != "bug" ||
		first["content"] != "Widget broken" || first["resolution_note"] != "Fixed the widget. See now" ||
		first["created_at"] != "2026-12-01T10:00:00Z" || first["resolved_at"] != "2026-12-03T09:30:00Z" {
		t.Fatalf("first = %v", first)
	}
	second := items[1]
	if second["status"] != "open" || second["resolution_note"] != nil || second["resolved_at"] != nil {
		t.Fatalf("open item leaked resolution data: %v", second)
	}
	for _, k := range []string{"name", "image_path", "client_token", "token"} {
		if _, ok := first[k]; ok {
			t.Fatalf("response leaks %q", k)
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestMyFeedbackUnknownTokenReturnsEmptyArray(t *testing.T) {
	r, mock := newFeedbackRouter(t)
	mock.ExpectQuery(`FROM feedback WHERE client_token IN`).WithArgs(tokA).
		WillReturnRows(sqlmock.NewRows([]string{"id", "type", "content", "status", "resolution_note", "created_at", "resolved_at"}))
	w := postMine(r, `{"tokens":["`+tokA+`"]}`)
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("status %d body %q", w.Code, w.Body)
	}
}

func TestMyFeedbackNoValidTokensSkipsDatabase(t *testing.T) {
	r, mock := newFeedbackRouter(t)
	for _, body := range []string{`{"tokens":[]}`, `{}`, `{"tokens":["short"]}`} {
		w := postMine(r, body)
		if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "[]" {
			t.Fatalf("%s: status %d body %q", body, w.Code, w.Body)
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestMyFeedbackRejectsBadBodyAndTooManyTokens(t *testing.T) {
	r, _ := newFeedbackRouter(t)
	if w := postMine(r, `not json`); w.Code != http.StatusBadRequest {
		t.Fatalf("bad json: %d", w.Code)
	}
	toks := make([]string, 51)
	for i := range toks {
		toks[i] = `"` + tokA + `"`
	}
	if w := postMine(r, `{"tokens":[`+strings.Join(toks, ",")+`]}`); w.Code != http.StatusBadRequest {
		t.Fatalf("51 tokens: %d", w.Code)
	}
}

func TestMyFeedbackAcceptsExactlyFiftyTokens(t *testing.T) {
	r, mock := newFeedbackRouter(t)
	toks := make([]string, 50)
	args := make([]driver.Value, 50)
	for i := range toks {
		tok := strings.Repeat("a", 30) + string(rune('0'+i/10)) + string(rune('0'+i%10))
		toks[i] = `"` + tok + `"`
		args[i] = tok
	}
	mock.ExpectQuery(`FROM feedback WHERE client_token IN`).WithArgs(args...).
		WillReturnRows(sqlmock.NewRows([]string{"id", "type", "content", "status", "resolution_note", "created_at", "resolved_at"}))
	if w := postMine(r, `{"tokens":[`+strings.Join(toks, ",")+`]}`); w.Code != http.StatusOK {
		t.Fatalf("50 tokens: %d %s", w.Code, w.Body)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSanitizeResolutionNote(t *testing.T) {
	cases := map[string]string{
		"Fixed in v6.5 (https://github.com/a/b/pull/1)": "Fixed in v6.5",
		"Fixed:  https://github.com/a/b/pull/1":         "Fixed",
		"  Added dark mode.\n\nThanks!  ":               "Added dark mode. Thanks!",
		"(https://github.com/a/b/pull/1)":               "",
		"Done ( ) -":                                    "Done",
		"":                                              "",
		"Fixed (https://a.b/c) and (https://d.e/f) both done": "Fixed and both done",
	}
	for in, want := range cases {
		if got := sanitizeResolutionNote(in); got != want {
			t.Errorf("sanitize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMigration008AddsClientToken(t *testing.T) {
	for _, m := range getMigrations() {
		if m.ID == 8 {
			if m.Name != "008_add_client_token_to_feedback" || !strings.Contains(m.SQL, "ADD COLUMN IF NOT EXISTS client_token") {
				t.Fatalf("migration 008 wrong: %+v", m)
			}
			return
		}
	}
	t.Fatal("migration 008 missing")
}
