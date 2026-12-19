package main

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

// SetupFeedbackRoutes configures all feedback-related routes
func SetupFeedbackRoutes(r *gin.Engine, db *sql.DB) {
	// REST API endpoints
	// POST /feedback - Submit feedback
	r.POST("/feedback", handleSubmitFeedback(db))

	// Web form routes (for browser UI)
	r.GET("/submit-feedback", func(c *gin.Context) {
		c.HTML(http.StatusOK, "feedback.html.tmpl", gin.H{})
	})
	r.POST("/submit-feedback", handleSubmitFeedback(db))

	// POST /feedback/mine - Status of the feedback an app submitted earlier, looked up by the tokens it kept
	r.POST("/feedback/mine", handleMyFeedback(db))
}

// newClientToken returns a random 32-hex-character token that identifies one submission to the app that sent it.
func newClientToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// handleSubmitFeedback returns a handler for submitting feedback
func handleSubmitFeedback(db *sql.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		// Get form values
		feedbackType := c.PostForm("type")
		name := c.PostForm("name")
		content := c.PostForm("content")

		// Validate feedback content
		if content == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Feedback content is required"})
			return
		}

		// Validate feedback type
		if feedbackType != "general" && feedbackType != "bug" && feedbackType != "feature" {
			feedbackType = "general" // Default to general if invalid type
		}

		// Handle image upload if provided
		var imagePath string
		file, header, err := c.Request.FormFile("image")
		if err == nil && header != nil {
			// Generate a unique filename
			filename := fmt.Sprintf("%d_%s", time.Now().Unix(), header.Filename)
			filepath := filepath.Join("uploads", filename)

			// Create the file
			out, err := os.Create(filepath)
			if err != nil {
				log.Println("Error creating file:", err)
				c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to save image"})
				return
			}
			defer out.Close()

			// Copy the uploaded file to the destination file
			_, err = io.Copy(out, file)
			if err != nil {
				log.Println("Error copying file:", err)
				c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to save image"})
				return
			}

			imagePath = filepath
		}

		token, err := newClientToken()
		if err != nil {
			log.Println("Error generating feedback token:", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to save feedback"})
			return
		}

		// Insert feedback into database
		var id int
		err = db.QueryRow(
			"INSERT INTO feedback (type, name, content, image_path, client_token) VALUES ($1, $2, $3, $4, $5) RETURNING id",
			feedbackType, name, content, imagePath, token,
		).Scan(&id)

		if err != nil {
			log.Println("Error inserting feedback:", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to save feedback"})
			return
		}

		go notifyNewFeedback(id, feedbackType, name, content, imagePath)

		c.JSON(http.StatusOK, gin.H{"success": true, "id": id, "token": token})
	}
}

const maxMyFeedbackTokens = 50

var (
	clientTokenPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)
	noteParenURL       = regexp.MustCompile(`\s*\(https?://[^)]*\)`)
	noteBareURL        = regexp.MustCompile(`https?://\S+`)
	noteEmptyParens    = regexp.MustCompile(`\(\s*\)`)
)

// sanitizeResolutionNote makes an admin-written note safe to show to the person who sent the feedback: it drops PR
// links (parenthesised first, then bare), tidies the whitespace and trims punctuation left dangling. "" means no note.
func sanitizeResolutionNote(note string) string {
	note = noteParenURL.ReplaceAllString(note, "")
	note = noteBareURL.ReplaceAllString(note, "")
	note = noteEmptyParens.ReplaceAllString(note, "")
	note = strings.Join(strings.Fields(note), " ")
	return strings.TrimRight(note, " :;,-\u2013\u2014(")
}

// myFeedbackItem is one entry of the POST /feedback/mine response.
type myFeedbackItem struct {
	ID             int     `json:"id"`
	Type           string  `json:"type"`
	Content        string  `json:"content"`
	Status         string  `json:"status"` // open, resolved
	ResolutionNote *string `json:"resolution_note"`
	CreatedAt      string  `json:"created_at"`
	ResolvedAt     *string `json:"resolved_at"`
}

// handleMyFeedback answers {"tokens": [...]} with the feedback those tokens belong to, newest first. Tokens are the
// only credential, so unknown or malformed ones are silently ignored: the response never reveals whether one exists.
func handleMyFeedback(db *sql.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			Tokens []string `json:"tokens"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request body"})
			return
		}
		if len(req.Tokens) > maxMyFeedbackTokens {
			c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("At most %d tokens per request", maxMyFeedbackTokens)})
			return
		}

		seen := map[string]bool{}
		var args []interface{}
		var placeholders []string
		for _, t := range req.Tokens {
			t = strings.ToLower(strings.TrimSpace(t))
			if !clientTokenPattern.MatchString(t) || seen[t] {
				continue
			}
			seen[t] = true
			args = append(args, t)
			placeholders = append(placeholders, fmt.Sprintf("$%d", len(args)))
		}

		items := []myFeedbackItem{}
		if len(args) == 0 {
			c.JSON(http.StatusOK, items)
			return
		}

		rows, err := db.Query(
			"SELECT id, type, content, status, resolution_note, created_at, resolved_at FROM feedback WHERE client_token IN ("+
				strings.Join(placeholders, ", ")+") ORDER BY created_at DESC, id DESC", args...)
		if err != nil {
			log.Println("Error querying own feedback:", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to load feedback"})
			return
		}
		defer rows.Close()

		for rows.Next() {
			var it myFeedbackItem
			var note sql.NullString
			var created time.Time
			var resolved sql.NullTime
			if err := rows.Scan(&it.ID, &it.Type, &it.Content, &it.Status, &note, &created, &resolved); err != nil {
				log.Println("Error scanning own feedback:", err)
				c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to load feedback"})
				return
			}
			it.CreatedAt = created.UTC().Format(time.RFC3339)
			if it.Status == "resolved" {
				if n := sanitizeResolutionNote(note.String); n != "" {
					it.ResolutionNote = &n
				}
				if resolved.Valid {
					r := resolved.Time.UTC().Format(time.RFC3339)
					it.ResolvedAt = &r
				}
			}
			items = append(items, it)
		}
		if err := rows.Err(); err != nil {
			log.Println("Error reading own feedback:", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to load feedback"})
			return
		}
		c.JSON(http.StatusOK, items)
	}
}
