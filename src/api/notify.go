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
	_ "time/tzdata" // the container may have no zoneinfo; the email shows Vancouver time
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
	var imageURLs []string
	if imagePath != "" {
		// Uploads are served publicly at /uploads/<file>, so the screenshot shows in the email itself.
		imageURLs = append(imageURLs, publicBaseURL()+"/uploads/"+url.PathEscape(filepath.Base(imagePath)))
	}
	subject, body := buildFeedbackEmail(id, feedbackType, name, content, imageURLs, time.Now())

	payload, _ := json.Marshal(map[string]string{
		"secret":  secret,
		"subject": subject,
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

const (
	emailAccent = "#A9492A" // --accent from templates/assets/site.css
	emailFont   = "-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Helvetica,Arial,sans-serif"
	emailTable  = `role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0"`
)

// emailPreview flattens whitespace and cuts to limit runes with an ellipsis.
func emailPreview(s string, limit int) string {
	flat := strings.Join(strings.Fields(s), " ")
	if r := []rune(flat); len(r) > limit {
		return string(r[:limit]) + "…"
	}
	return flat
}

// buildFeedbackEmail returns the subject and HTML of the new-feedback alert, in the design shared with Spawn and
// Car Advisor: table layout, inline styles only. Everything user-supplied is escaped; only https images are embedded.
func buildFeedbackEmail(id int, feedbackType, name, content string, imageURLs []string, now time.Time) (subject, body string) {
	esc := html.EscapeString
	label, badge := "Feedback", "#71717a"
	switch feedbackType {
	case "bug":
		label, badge = "Bug", "#dc2626"
	case "feature":
		label, badge = "Feature request", "#2563eb"
	}
	if name == "" {
		name = "Anonymous"
	}
	if loc, err := time.LoadLocation("America/Vancouver"); err == nil {
		now = now.In(loc)
	}
	when := now.Format("Jan 2, 3:04 PM")

	var b strings.Builder
	w := func(format string, args ...any) { fmt.Fprintf(&b, format, args...) }
	w(`<!DOCTYPE html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"></head>`)
	w(`<body style="margin:0;padding:0;background:#f4f4f5">`)
	w(`<div style="display:none;max-height:0;overflow:hidden;opacity:0">%s</div>`, esc(emailPreview(content, 90)))
	w(`<table %s style="background:#f4f4f5"><tr><td align="center" style="padding:24px 12px">`, emailTable)
	w(`<table %s style="max-width:560px;background:#ffffff;border:1px solid #e4e4e7;border-radius:14px;`+
		`border-collapse:separate;overflow:hidden;font-family:%s;font-size:15px;line-height:1.5;color:#18181b">`, emailTable, emailFont)
	// Header strip
	w(`<tr><td style="background:%s;padding:16px;color:#ffffff"><table %s><tr>`+
		`<td style="font-size:16px;font-weight:700;color:#ffffff">Quote Droplet</td>`+
		`<td align="right" style="font-size:12px;color:#ffffff">%s</td></tr></table></td></tr>`, emailAccent, emailTable, esc(when))
	// Title row
	w(`<tr><td style="padding:20px 20px 4px 20px"><table role="presentation" cellpadding="0" cellspacing="0" border="0"><tr>`+
		`<td style="background:%s;color:#ffffff;font-size:12px;font-weight:700;border-radius:999px;padding:3px 10px">%s</td>`+
		`<td style="padding-left:10px;font-size:18px;font-weight:700;color:#18181b">New feedback</td></tr></table></td></tr>`, badge, esc(label))
	// Who
	w(`<tr><td style="padding:8px 20px 0 20px"><span style="font-weight:700;color:#18181b">%s</span></td></tr>`, esc(name))
	// Message
	w(`<tr><td style="padding:14px 20px 0 20px"><div style="background:#fafafa;border-left:3px solid %s;border-radius:8px;`+
		`padding:12px 14px;white-space:pre-wrap;font-size:15px;line-height:1.5;color:#18181b">%s</div></td></tr>`, emailAccent, esc(content))
	// Screenshots
	for _, u := range imageURLs {
		if !strings.HasPrefix(u, "https://") {
			continue
		}
		w(`<tr><td style="padding:12px 20px 0 20px"><a href="%[1]s"><img src="%[1]s" alt="Screenshot" width="100%%" `+
			`style="max-width:520px;border-radius:10px;border:1px solid #e4e4e7;display:block"></a></td></tr>`, esc(u))
	}
	// Button
	w(`<tr><td style="padding:20px"><table role="presentation" cellpadding="0" cellspacing="0" border="0"><tr>`+
		`<td bgcolor="%[1]s" style="background:%[1]s;border-radius:10px"><a href="%[2]s" style="display:inline-block;`+
		`padding:12px 20px;color:#ffffff;font-size:14px;font-weight:700;text-decoration:none;border-radius:10px">`+
		`Open admin portal</a></td></tr></table></td></tr>`, emailAccent, esc(adminPortalURL))
	// Footer
	w(`<tr><td align="center" style="padding:16px;font-size:12px;color:#71717a">Feedback ID %d</td></tr>`, id)
	w(`</table></td></tr></table></body></html>`)

	return "Quote Droplet · " + label + ": " + emailPreview(content, 60), b.String()
}
