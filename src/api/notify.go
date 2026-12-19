package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// notifyNewFeedback emails Daniel about a new submission through a Google Apps Script relay that sends from his own
// Gmail to himself (Railway blocks outbound SMTP, and alerts must not come from another product's domain).
// It does nothing unless MAIL_RELAY_URL and MAIL_RELAY_SECRET are both set.
// Call it in a goroutine so a slow or failed send never delays the user.
func notifyNewFeedback(id int, feedbackType, name, content, imagePath string) {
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
	if imagePath != "" {
		// Uploads are served publicly at /uploads/<file>, so the screenshot shows in the email itself.
		src := html.EscapeString(publicBaseURL() + "/uploads/" + url.PathEscape(filepath.Base(imagePath)))
		body += fmt.Sprintf("<p><a href=\"%s\"><img src=\"%s\" alt=\"Screenshot\" width=\"320\" "+
			"style=\"max-width:100%%;height:auto;border:1px solid #ddd;border-radius:8px\"></a></p>", src, src)
	}
	body += fmt.Sprintf("<p><a href=\"%s\">Open admin portal</a></p>", html.EscapeString(adminPortalURL))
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

// adminPortalURL is where Daniel reviews and resolves feedback.
const adminPortalURL = "https://quote-dropper-production.up.railway.app/admin"

// publicBaseURL is where this service is reachable from outside (PUBLIC_URL, else the production Railway domain).
func publicBaseURL() string {
	if u := strings.TrimRight(os.Getenv("PUBLIC_URL"), "/"); u != "" {
		return u
	}
	return "https://quote-dropper-production.up.railway.app"
}
