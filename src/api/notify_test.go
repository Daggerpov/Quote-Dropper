package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestNotifyNewFeedbackPostsEscapedEmailToRelay(t *testing.T) {
	var got map[string]any
	var contentType string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		contentType = r.Header.Get("Content-Type")
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	t.Setenv("MAIL_RELAY_URL", srv.URL)
	t.Setenv("MAIL_RELAY_SECRET", "s3cret")

	t.Setenv("PUBLIC_URL", "https://qd.example/")
	notifyNewFeedback(7, "bug", "", "Widget <script>breaks</script>", "uploads/1700000000_my shot.png")

	if contentType != "application/json" {
		t.Fatalf("content type = %q", contentType)
	}
	if got["secret"] != "s3cret" || got["name"] != "Quote Droplet" {
		t.Fatalf("secret/name = %v / %v", got["secret"], got["name"])
	}
	if _, ok := got["to"]; ok {
		t.Fatal("relay payload must not choose a recipient")
	}
	if s := got["subject"].(string); !strings.Contains(s, "Bug") || !strings.Contains(s, "Widget") {
		t.Fatalf("subject = %q", s)
	}
	h := got["html"].(string)
	if strings.Contains(h, "<script>") || !strings.Contains(h, "&lt;script&gt;") || !strings.Contains(h, "Anonymous") {
		t.Fatalf("html not escaped or missing name: %q", h)
	}
	if !strings.Contains(h, `<img src="https://qd.example/uploads/1700000000_my%20shot.png"`) {
		t.Fatalf("screenshot not inline: %q", h)
	}
	if !strings.Contains(h, `<a href="https://quote-dropper-production.up.railway.app/admin"`) {
		t.Fatalf("admin portal link missing: %q", h)
	}
}

func TestNotifyNewFeedbackFollowsRelayRedirect(t *testing.T) {
	final := false
	dest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		final = true
		_, _ = w.Write([]byte("ok"))
	}))
	defer dest.Close()
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, dest.URL, http.StatusFound)
	}))
	defer relay.Close()
	t.Setenv("MAIL_RELAY_URL", relay.URL)
	t.Setenv("MAIL_RELAY_SECRET", "s3cret")

	notifyNewFeedback(2, "general", "Sam", "hi", "")

	if !final {
		t.Fatal("did not follow the relay's redirect")
	}
}

func TestNotifyNewFeedbackDisabledWithoutConfig(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true }))
	defer srv.Close()
	for _, env := range [][2]string{{"", ""}, {srv.URL, ""}, {"", "s3cret"}} {
		t.Setenv("MAIL_RELAY_URL", env[0])
		t.Setenv("MAIL_RELAY_SECRET", env[1])
		notifyNewFeedback(1, "general", "x", "y", "")
	}
	if called {
		t.Fatal("sent an email without both MAIL_RELAY_URL and MAIL_RELAY_SECRET")
	}
}

func TestBuildFeedbackEmail(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 30, 0, 0, time.UTC)
	loc, _ := time.LoadLocation("America/Vancouver")
	wantWhen := now.In(loc).Format("Jan 2, 3:04 PM")
	subject, h := buildFeedbackEmail(9, "feature", "Sam <b>", "Idea <script>x</script>\nsecond line",
		[]string{"https://img.example/a.png", "http://insecure.example/b.png"}, now)
	if subject != "Quote Droplet · Feature request: Idea <script>x</script> second line" {
		t.Fatalf("subject = %q", subject)
	}
	for _, want := range []string{wantWhen, "#A9492A", "#2563eb", "Sam &lt;b&gt;", "&lt;script&gt;", "Feedback ID 9",
		"Open admin portal", "display:none;max-height:0"} {
		if !strings.Contains(h, want) {
			t.Fatalf("missing %q in %s", want, h)
		}
	}
	if strings.Contains(h, "<script>") || strings.Contains(h, "insecure.example") || strings.Count(h, "<img ") != 1 {
		t.Fatalf("escaping or image filtering wrong: %s", h)
	}
	if _, anon := buildFeedbackEmail(1, "weird", "", "x", nil, now); !strings.Contains(anon, "Anonymous") || !strings.Contains(anon, ">Feedback</td>") {
		t.Fatal("anonymous or default type missing")
	}
}
