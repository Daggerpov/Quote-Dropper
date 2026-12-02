package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

// notifyNewFeedback emails Daniel about a new submission through a Google Apps Script relay that sends from his own
// Gmail to himself (Railway blocks outbound SMTP, and alerts must not come from another product's domain).
// It does nothing unless MAIL_RELAY_URL and MAIL_RELAY_SECRET are both set.
// Call it in a goroutine so a slow or failed send never delays the user.
func notifyNewFeedback(id int, feedbackType, name, content string, hasImage bool) {
	relayURL := os.Getenv("MAIL_RELAY_URL")
	secret := os.Getenv("MAIL_RELAY_SECRET")
	if relayURL == "" || secret == "" {
		return
	}
	if name == "" {
		name = "Anonymous"
	}

	preview := strings.Join(strings.Fields(content), " ")
	if r := []rune(preview); len(r) > 60 {
		preview = string(r[:60]) + "…"
	}
	body := fmt.Sprintf(
		"<h2>New Quote Droplet feedback: %s</h2><p><b>From:</b> %s</p><p style=\"white-space:pre-wrap\">%s</p>",
		html.EscapeString(feedbackType), html.EscapeString(name), html.EscapeString(content))
	if hasImage {
		body += "<p>An image was attached; see the admin page.</p>"
	}
	body += fmt.Sprintf("<p style=\"color:#888\">Feedback ID %d</p>", id)

	payload, _ := json.Marshal(map[string]string{
		"secret":  secret,
		"subject": fmt.Sprintf("Quote Droplet feedback (%s): %s", feedbackType, preview),
		"html":    body,
		"name":    "Quote Droplet",
	})
	req, err := http.NewRequest(http.MethodPost, relayURL, bytes.NewReader(payload))
	if err != nil {
		log.Println("Feedback email failed:", err)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	// Apps Script answers /exec with a 302 to googleusercontent.com; the default client follows it.
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		log.Println("Feedback email failed:", err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		log.Println("Feedback email failed: HTTP", resp.StatusCode)
	}
}
