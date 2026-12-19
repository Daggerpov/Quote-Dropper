package main

import (
	"crypto/subtle"
	"database/sql"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

// AdminRoutes sets up all admin-related routes
func AdminRoutes(r *gin.Engine, db *sql.DB) {
	// Get admin credentials from environment
	adminUsername := os.Getenv("ADMIN_USERNAME")
	adminPassword := os.Getenv("ADMIN_PASSWORD")

	// Admin group with basic auth
	admin := r.Group("/admin", BasicAuth(adminUsername, adminPassword))
	{
		// Admin page to manage unapproved quotes
		admin.GET("", func(c *gin.Context) {
			unapprovedQuotes, err := getUnapprovedQuotes(db)
			if err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch unapproved quotes"})
				return
			}
			c.HTML(http.StatusOK, "admin.html.tmpl", gin.H{"quotes": unapprovedQuotes})
		})

		// Quote management
		admin.POST("/quotes/:id/approve", handleApproveQuote(db))
		admin.DELETE("/quotes/:id", handleDismissQuote(db))
		admin.PUT("/quotes/:id", handleEditQuote(db))

		// Search endpoints
		admin.GET("/quotes/search", handleSearchQuotes(db))

		// Feedback management
		admin.GET("/feedback", handleViewFeedback(db))
		admin.DELETE("/feedback/:id", handleDeleteFeedback(db))
		admin.POST("/feedback/:id/resolve", handleResolveFeedback(db))
		admin.POST("/feedback/:id/reopen", handleReopenFeedback(db))
		admin.POST("/feedback/:id/archive", handleArchiveFeedback(db, true))
		admin.POST("/feedback/:id/unarchive", handleArchiveFeedback(db, false))

		// Migration status
		admin.GET("/migrations", handleViewMigrations(db))
	}
}

// BasicAuth middleware function
func BasicAuth(username, password string) gin.HandlerFunc {
	return func(c *gin.Context) {
		user, pass, ok := c.Request.BasicAuth()
		if !ok || subtle.ConstantTimeCompare([]byte(user), []byte(username)) != 1 || subtle.ConstantTimeCompare([]byte(pass), []byte(password)) != 1 {
			c.Header("WWW-Authenticate", "Basic realm=Restricted")
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"message": "Unauthorized access"})
			return
		}
		c.Next()
	}
}

// getUnapprovedQuotes fetches all unapproved quotes from the database
func getUnapprovedQuotes(db *sql.DB) ([]quote, error) {
	rows, err := db.Query("SELECT id, text, author, classification, likes, submitter_name, created_at, updated_at FROM quotes WHERE approved = false AND rejected = false ORDER BY created_at DESC")
	if err != nil {
		log.Println("Error fetching unapproved quotes:", err)
		return nil, err
	}
	defer rows.Close()

	return scanQuotesWithSubmitterAndTimestamps(rows)
}

// handleApproveQuote creates a handler for approving quotes
func handleApproveQuote(db *sql.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"message": "Invalid quote ID."})
			return
		}

		// Check if there's edited quote data in the request body
		var editedQuote quote
		if err := c.ShouldBindJSON(&editedQuote); err == nil {
			// If edited data was provided, update the quote first
			if editedQuote.EditText != "" {
				// Check if edited quote text already exists in another quote
				var existingID int
				err = db.QueryRow("SELECT id FROM quotes WHERE text = $1 AND id != $2", editedQuote.EditText, id).Scan(&existingID)
				if err == nil {
					c.AbortWithStatusJSON(http.StatusConflict, gin.H{"message": "Edited quote text already exists in the database."})
					return
				} else if err != sql.ErrNoRows {
					log.Println(err)
					c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"message": "Failed to check if edited quote already exists in the database."})
					return
				}

				// Update the quote with edited values and approve it
				_, err = db.Exec("UPDATE quotes SET text = $1, author = $2, classification = $3, approved = true, approved_at = COALESCE(approved_at, CURRENT_TIMESTAMP), updated_at = CURRENT_TIMESTAMP WHERE id = $4",
					editedQuote.EditText, editedQuote.EditAuthor, editedQuote.EditClassification, id)
				if err != nil {
					log.Println(err)
					c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"message": "Failed to approve the quote."})
					return
				}
			} else {
				// No edit text provided, just approve
				_, err = db.Exec("UPDATE quotes SET approved = true, approved_at = COALESCE(approved_at, CURRENT_TIMESTAMP), updated_at = CURRENT_TIMESTAMP WHERE id = $1", id)
				if err != nil {
					log.Println(err)
					c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"message": "Failed to approve the quote."})
					return
				}
			}
		} else {
			// No JSON body provided, just approve
			_, err = db.Exec("UPDATE quotes SET approved = true, approved_at = COALESCE(approved_at, CURRENT_TIMESTAMP), updated_at = CURRENT_TIMESTAMP WHERE id = $1", id)
			if err != nil {
				log.Println(err)
				c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"message": "Failed to approve the quote."})
				return
			}
		}

		c.JSON(http.StatusOK, gin.H{"message": "Quote approved successfully."})
	}
}

// handleDismissQuote creates a handler for dismissing (deleting) quotes
func handleDismissQuote(db *sql.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"message": "Invalid quote ID."})
			return
		}

		// Quotes with a submitter_id are kept and marked rejected so the submitter can see the outcome
		result, err := db.Exec("UPDATE quotes SET rejected = true, updated_at = CURRENT_TIMESTAMP WHERE id = $1 AND approved = false AND submitter_id IS NOT NULL", id)
		if err == nil {
			if rowsAffected, raErr := result.RowsAffected(); raErr == nil && rowsAffected == 0 {
				_, err = db.Exec("DELETE FROM quotes WHERE id = $1", id)
			}
		}
		if err != nil {
			log.Println(err)
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"message": "Failed to dismiss the quote."})
			return
		}

		c.JSON(http.StatusOK, gin.H{"message": "Quote dismissed successfully."})
	}
}

// handleSearchQuotes creates a handler for searching quotes by keyword
// Supports: ?q=keyword, ?category=X
func handleSearchQuotes(db *sql.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		keyword := c.Query("q")
		if keyword == "" {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "Search query parameter 'q' is required"})
			return
		}

		category := c.Query("category") // Optional category parameter

		// SQL query with optional category filter
		query := "SELECT id, text, author, classification, likes, submitter_name, created_at, updated_at FROM quotes WHERE text ILIKE '%' || $1 || '%'"

		// If category is provided, add it to the WHERE clause
		if category != "" && category != "all" {
			query += " AND classification = $2"
		}

		query += " LIMIT 5"

		var rows *sql.Rows
		var err error

		// Execute query with or without the category parameter
		if category != "" && category != "all" {
			rows, err = db.Query(query, keyword, category)
		} else {
			rows, err = db.Query(query, keyword)
		}

		if err != nil {
			log.Println(err)
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"message": "Failed to search quotes from the database."})
			return
		}
		defer rows.Close()

		quotes, err := scanQuotesWithSubmitterAndTimestamps(rows)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"message": "Error processing search results."})
			return
		}

		c.IndentedJSON(http.StatusOK, quotes)
	}
}

// handleSearchByAuthor creates a handler for searching quotes by author
func handleSearchByAuthor(db *sql.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		author := c.Param("author")
		// Replace hyphens with spaces and convert to lowercase
		author = strings.ReplaceAll(strings.ToLower(author), "-", " ")

		rows, err := db.Query("SELECT id, text, author, classification, likes, submitter_name, created_at, updated_at FROM quotes WHERE lower(author) LIKE '%' || $1 || '%'", author)
		if err != nil {
			log.Println(err)
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"message": "Failed to search quotes from the database."})
			return
		}
		defer rows.Close()

		quotes, err := scanQuotesWithSubmitterAndTimestamps(rows)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"message": "Error processing search results."})
			return
		}

		c.IndentedJSON(http.StatusOK, quotes)
	}
}

// handleEditQuote creates a handler for editing quotes
func handleEditQuote(db *sql.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"message": "Invalid quote ID."})
			return
		}

		var editedQuote quote
		if err := c.ShouldBindJSON(&editedQuote); err != nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"message": "Invalid request body."})
			return
		}

		// Check if edited quote text already exists
		var existingID int
		err = db.QueryRow("SELECT id FROM quotes WHERE text = $1 AND id != $2", editedQuote.EditText, id).Scan(&existingID)
		if err == nil {
			c.AbortWithStatusJSON(http.StatusConflict, gin.H{"message": "Edited quote text already exists in the database."})
			return
		} else if err != sql.ErrNoRows {
			log.Println(err)
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"message": "Failed to check if edited quote already exists in the database."})
			return
		}

		// Update the quote
		_, err = db.Exec("UPDATE quotes SET text = $1, author = $2, classification = $3, updated_at = CURRENT_TIMESTAMP WHERE id = $4",
			editedQuote.EditText, editedQuote.EditAuthor, editedQuote.EditClassification, id)
		if err != nil {
			log.Println(err)
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"message": "Failed to update the quote."})
			return
		}

		c.JSON(http.StatusOK, gin.H{"message": "Quote updated successfully."})
	}
}

// feedbackStatusFilter maps the ?status= query value to a WHERE clause. Unknown values are rejected; empty means "all",
// which keeps the endpoint backward compatible with callers that never pass it. Archived items only show up
// under "archived".
func feedbackStatusFilter(status string) (where string, ok bool) {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "", "all":
		return " WHERE archived_at IS NULL", true
	case "open":
		return " WHERE status = 'open' AND archived_at IS NULL", true
	case "resolved":
		return " WHERE status = 'resolved' AND archived_at IS NULL", true
	case "archived":
		return " WHERE archived_at IS NOT NULL", true
	default:
		return "", false
	}
}

// handleViewFeedback creates a handler for viewing feedback. Optional ?status=open|resolved|archived|all (default all, which excludes archived).
func handleViewFeedback(db *sql.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		where, ok := feedbackStatusFilter(c.Query("status"))
		if !ok {
			c.JSON(http.StatusBadRequest, gin.H{"error": "status must be open, resolved, archived or all"})
			return
		}
		rows, err := db.Query("SELECT id, type, name, content, image_path, created_at, status, resolved_at, resolution_note, archived_at FROM feedback" + where + " ORDER BY created_at DESC")
		if err != nil {
			log.Println("Error fetching feedback:", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch feedback"})
			return
		}
		defer rows.Close()

		feedbackItems := []feedback{}

		for rows.Next() {
			var f feedback
			var name, imagePath, note sql.NullString
			var resolvedAt, archivedAt sql.NullTime
			if err := rows.Scan(&f.ID, &f.Type, &name, &f.Content, &imagePath, &f.CreatedAt, &f.Status, &resolvedAt, &note, &archivedAt); err != nil {
				log.Println("Error scanning feedback row:", err)
				c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to process feedback data"})
				return
			}
			f.Name = name.String
			f.ImagePath = imagePath.String
			if resolvedAt.Valid {
				t := resolvedAt.Time
				f.ResolvedAt = &t
			}
			if archivedAt.Valid {
				t := archivedAt.Time
				f.ArchivedAt = &t
			}
			if note.Valid {
				n := note.String
				f.ResolutionNote = &n
			}

			feedbackItems = append(feedbackItems, f)
		}

		if err := rows.Err(); err != nil {
			log.Println("Error iterating feedback rows:", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Database error"})
			return
		}

		c.JSON(http.StatusOK, feedbackItems)
	}
}

// handleResolveFeedback marks a submission resolved. Optional JSON body {"note": "..."}.
func handleResolveFeedback(db *sql.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"message": "Invalid feedback ID."})
			return
		}
		var body struct {
			Note string `json:"note"`
		}
		if c.Request.ContentLength != 0 {
			if err := c.ShouldBindJSON(&body); err != nil {
				c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"message": "Body must be JSON like {\"note\": \"...\"}."})
				return
			}
		}
		var note any
		if n := strings.TrimSpace(body.Note); n != "" {
			note = n
		}
		res, err := db.Exec("UPDATE feedback SET status = 'resolved', resolved_at = NOW(), resolution_note = $2 WHERE id = $1", id, note)
		if err != nil {
			log.Println("Error resolving feedback:", err)
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"message": "Failed to resolve feedback."})
			return
		}
		if n, _ := res.RowsAffected(); n == 0 {
			c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"message": "Feedback not found."})
			return
		}
		c.JSON(http.StatusOK, gin.H{"id": id, "status": "resolved", "resolution_note": note})
	}
}

// handleReopenFeedback puts a resolved submission back to open and clears its resolution.
func handleReopenFeedback(db *sql.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"message": "Invalid feedback ID."})
			return
		}
		res, err := db.Exec("UPDATE feedback SET status = 'open', resolved_at = NULL, resolution_note = NULL WHERE id = $1", id)
		if err != nil {
			log.Println("Error reopening feedback:", err)
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"message": "Failed to reopen feedback."})
			return
		}
		if n, _ := res.RowsAffected(); n == 0 {
			c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"message": "Feedback not found."})
			return
		}
		c.JSON(http.StatusOK, gin.H{"id": id, "status": "open"})
	}
}

// handleArchiveFeedback archives (or unarchives) a submission. Archiving only hides it from the admin lists: status,
// resolution and what the submitter sees are untouched, and nobody is notified.
func handleArchiveFeedback(db *sql.DB, archive bool) gin.HandlerFunc {
	query := "UPDATE feedback SET archived_at = NULL WHERE id = $1"
	verb := "unarchive"
	if archive {
		// COALESCE keeps the original time when archiving twice.
		query = "UPDATE feedback SET archived_at = COALESCE(archived_at, NOW()) WHERE id = $1"
		verb = "archive"
	}
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"message": "Invalid feedback ID."})
			return
		}
		res, err := db.Exec(query, id)
		if err != nil {
			log.Printf("Error trying to %s feedback: %v", verb, err)
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"message": "Failed to " + verb + " feedback."})
			return
		}
		if n, _ := res.RowsAffected(); n == 0 {
			c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"message": "Feedback not found."})
			return
		}
		c.JSON(http.StatusOK, gin.H{"id": id, "archived": archive})
	}
}

// handleDeleteFeedback creates a handler for deleting feedback
func handleDeleteFeedback(db *sql.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"message": "Invalid feedback ID."})
			return
		}

		// Get image path before deleting
		var imagePath string
		err = db.QueryRow("SELECT image_path FROM feedback WHERE id = $1", id).Scan(&imagePath)

		// If there's an image, attempt to delete it
		if err == nil && imagePath != "" {
			_ = os.Remove(imagePath)
		}

		// Delete the feedback from the database
		_, err = db.Exec("DELETE FROM feedback WHERE id = $1", id)
		if err != nil {
			log.Println(err)
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"message": "Failed to delete feedback."})
			return
		}

		c.JSON(http.StatusOK, gin.H{"message": "Feedback deleted successfully."})
	}
}

// handleViewMigrations creates a handler for viewing migration status
func handleViewMigrations(db *sql.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		status, err := getMigrationStatus(db)
		if err != nil {
			log.Println("Error fetching migration status:", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch migration status"})
			return
		}

		c.JSON(http.StatusOK, gin.H{"migrations": status})
	}
}
