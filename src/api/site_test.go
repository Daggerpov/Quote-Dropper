package main

import (
	"compress/gzip"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
)

func testTemplates(t *testing.T) *template.Template {
	t.Helper()
	tmpl, err := template.New("").Funcs(template.FuncMap{"isAuthorValid": isAuthorValid}).ParseGlob("templates/*.tmpl")
	if err != nil {
		t.Fatal(err)
	}
	return tmpl
}

func sampleQuotes() []siteQuote {
	var qs []siteQuote
	id := 1
	add := func(text, author, topic string, likes int) {
		qs = append(qs, siteQuote{ID: id, Text: text, Author: author, Topic: topic, Likes: likes})
		id++
	}
	add("We suffer more often in imagination than in reality.", "Seneca", "wisdom", 10)
	add("Luck is what happens when preparation meets opportunity.", "Seneca", "wisdom", 30)
	add("It is not that we have a short time to live, but that we waste a lot of it.", "Seneca", "philosophy", 20)
	add("Two quotes only <script>alert(1)</script> & \"co\"", "Zeno", "wisdom", 1)
	add("Second Zeno quote.", "Zeno", "wisdom", 1)
	add("Unknown author quote one.", "", "motivation", 5)
	add("Unknown author quote two.", "", "motivation", 5)
	add("Unknown author quote three.", "", "motivation", 5)
	add("Placeholder quote.", "", "discipline", 5)
	add("Café quote one.", "José Ortega", "love", 2)
	add("Café quote two.", "Jose Ortega", "love", 2)
	add("Café quote three.", "José Ortega", "inspiration", 2)
	add("Misspelled category.", "Seneca", "philosophy", 0)
	return qs
}

func TestSlugifyAndCleanAuthor(t *testing.T) {
	cases := map[string]string{"Marcus Aurelius": "marcus-aurelius", "José Ortega": "jose-ortega", "  Al-Ghazali!! ": "al-ghazali", "Franklin D. Roosevelt": "franklin-d-roosevelt", "!!!": ""}
	for in, want := range cases {
		if got := slugify(in); got != want {
			t.Errorf("slugify(%q) = %q, want %q", in, got, want)
		}
	}
	for _, a := range []string{"", "  ", "Unknown Author", "unknown", "NULL", "null"} {
		if cleanAuthor(a) != "" {
			t.Errorf("cleanAuthor(%q) should be empty", a)
		}
	}
	if cleanAuthor("  Seneca ") != "Seneca" {
		t.Error("cleanAuthor should trim")
	}
}

func TestGroupAuthorsThresholdAndMerge(t *testing.T) {
	authors := groupAuthors(sampleQuotes())
	var slugs []string
	for _, a := range authors {
		slugs = append(slugs, a.Slug)
	}
	got := strings.Join(slugs, ",")
	if got != "seneca,jose-ortega" {
		t.Fatalf("authors = %s, want seneca,jose-ortega (Zeno has only 2 quotes)", got)
	}
	if authors[1].Name != "José Ortega" {
		t.Errorf("most common spelling should win, got %q", authors[1].Name)
	}
	// most liked first
	if authors[0].Quotes[0].Likes != 30 {
		t.Errorf("author quotes should be sorted by likes, first has %d", authors[0].Quotes[0].Likes)
	}
}

func buildSample(t *testing.T) *siteSnapshot {
	t.Helper()
	b := siteBuilder{tmpl: testTemplates(t), base: "https://example.test"}
	snap, err := b.build(sampleQuotes(), time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

var ldRe = regexp.MustCompile(`(?s)<script type="application/ld\+json">(.*?)</script>`)

func jsonLDOf(t *testing.T, html string) map[string]interface{} {
	t.Helper()
	m := ldRe.FindStringSubmatch(html)
	if m == nil {
		t.Fatal("no JSON-LD found")
	}
	var v map[string]interface{}
	if err := json.Unmarshal([]byte(m[1]), &v); err != nil {
		t.Fatalf("JSON-LD does not parse: %v", err)
	}
	return v
}

func TestBuildPages(t *testing.T) {
	snap := buildSample(t)

	for _, path := range []string{"/", "/topics", "/authors", "/sitemap.xml", "/llms.txt", "/topics/wisdom", "/topics/love", "/authors/seneca", "/authors/jose-ortega"} {
		if snap.pages[path] == nil {
			t.Errorf("missing page %s", path)
		}
	}
	if snap.pages["/authors/zeno"] != nil {
		t.Error("an author with 2 quotes must not get a page")
	}
	for _, d := range topicDefs {
		if snap.pages["/topics/"+d.Slug] == nil {
			t.Errorf("missing topic page %s", d.Slug)
		}
	}

	home := string(snap.pages["/"].body)
	for _, want := range []string{
		"<title>Quote Droplet: Daily Quote Widget for iPhone, iPad &amp; Mac</title>",
		`<link rel="canonical" href="https://example.test/">`,
		`<meta name="apple-itunes-app" content="app-id=6455084603">`,
		`<meta property="og:title"`, `<meta name="twitter:card"`,
		"https://apps.apple.com/app/id6455084603",
		"What is the best quote widget app for iPhone?",
		`href="/topics/wisdom"`, `href="/authors/seneca"`,
	} {
		if !strings.Contains(home, want) {
			t.Errorf("home page missing %q", want)
		}
	}
	graph := jsonLDOf(t, home)["@graph"].([]interface{})
	types := map[string]bool{}
	for _, n := range graph {
		node := n.(map[string]interface{})
		types[node["@type"].(string)] = true
		if node["@type"] == "FAQPage" && len(node["mainEntity"].([]interface{})) != 7 {
			t.Error("FAQPage should have 7 questions")
		}
	}
	for _, ty := range []string{"Organization", "WebSite", "MobileApplication", "FAQPage"} {
		if !types[ty] {
			t.Errorf("home JSON-LD missing %s", ty)
		}
	}
	if n := strings.Count(home, `class="faq-item"`); n != 7 {
		t.Errorf("home shows %d FAQ items, want 7", n)
	}

	wisdom := string(snap.pages["/topics/wisdom"].body)
	if !strings.Contains(wisdom, "<h1 class=\"page-title\">Stoic Wisdom Quotes</h1>") {
		t.Error("topic page H1 missing")
	}
	if !strings.Contains(wisdom, "<blockquote>&ldquo;Luck is what happens") {
		t.Error("topic page should list quotes in a blockquote")
	}
	if strings.Count(wisdom, `class="cta"`) != 2 {
		t.Error("topic page should have the App Store CTA at the top and bottom")
	}
	if strings.Contains(wisdom, "<script>alert(1)") {
		t.Error("quote text must be HTML-escaped")
	}
	if !strings.Contains(wisdom, `<a href="/authors/seneca">Seneca</a>`) {
		t.Error("author with a page should be linked")
	}
	if strings.Contains(wisdom, `href="/authors/zeno"`) {
		t.Error("author without a page must not be linked")
	}
	if strings.Index(wisdom, "Luck is what happens") > strings.Index(wisdom, "We suffer more often") {
		t.Error("quotes should be ordered by likes")
	}
	// the misspelled/odd category quotes still count: Seneca has 4 quotes
	seneca := string(snap.pages["/authors/seneca"].body)
	if !strings.Contains(seneca, "Seneca Quotes: 4 Hand-Picked Quotes") {
		t.Error("author title should show the quote count")
	}
	for _, p := range []string{"/topics/wisdom", "/authors/seneca"} {
		ld := jsonLDOf(t, string(snap.pages[p].body))["@graph"].([]interface{})
		item := ld[0].(map[string]interface{})["mainEntity"].(map[string]interface{})
		if item["@type"] != "ItemList" || int(item["numberOfItems"].(float64)) == 0 {
			t.Errorf("%s: ItemList JSON-LD missing", p)
		}
	}
	if strings.Contains(string(snap.pages["/topics/discipline"].body), "Unknown") {
		t.Error("placeholder authors must not be shown")
	}

	sm := string(snap.pages["/sitemap.xml"].body)
	for _, want := range []string{"<loc>https://example.test/</loc>", "<loc>https://example.test/topics/wisdom</loc>", "<loc>https://example.test/authors/seneca</loc>", "<loc>https://example.test/authors</loc>", "<lastmod>2026-12-09</lastmod>"} {
		if !strings.Contains(sm, want) {
			t.Errorf("sitemap missing %s", want)
		}
	}
	if got := strings.Count(sm, "<url>"); got != 1+1+7+1+2 {
		t.Errorf("sitemap has %d urls", got)
	}
	llms := string(snap.pages["/llms.txt"].body)
	if !strings.Contains(llms, "# Quote Droplet") || !strings.Contains(llms, "https://example.test/topics/wisdom") || !strings.Contains(llms, "**Is Quote Droplet free?**") {
		t.Error("llms.txt incomplete")
	}
}

func TestRobotsTxt(t *testing.T) {
	b := siteBuilder{base: "https://example.test"}
	robots := string(b.robotsTxt())
	for _, bot := range []string{"*", "GPTBot", "ClaudeBot", "PerplexityBot", "Google-Extended", "OAI-SearchBot", "Bingbot"} {
		if !strings.Contains(robots, "User-agent: "+bot+"\nAllow: /\nDisallow: /admin\n") {
			t.Errorf("robots.txt missing group for %s", bot)
		}
	}
	if !strings.Contains(robots, "Sitemap: https://example.test/sitemap.xml") {
		t.Error("robots.txt missing sitemap")
	}
}

func newSiteTestRouter(t *testing.T, quotes []siteQuote) (*gin.Engine, *siteCache) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	s := &siteCache{
		load:    func() ([]siteQuote, error) { return quotes, nil },
		builder: siteBuilder{tmpl: testTemplates(t), base: "https://example.test"},
		ttl:     time.Hour,
	}
	r := gin.New()
	registerSiteRoutes(r, s)
	return r, s
}

func doReq(r http.Handler, method, path string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestSiteHandlers(t *testing.T) {
	r, _ := newSiteTestRouter(t, sampleQuotes())

	for _, p := range []string{"/", "/topics", "/topics/wisdom", "/authors", "/authors/seneca", "/sitemap.xml", "/robots.txt", "/llms.txt"} {
		w := doReq(r, http.MethodGet, p, nil)
		if w.Code != 200 {
			t.Errorf("GET %s = %d", p, w.Code)
		}
		if cc := w.Header().Get("Cache-Control"); !strings.Contains(cc, "max-age=3600") {
			t.Errorf("GET %s Cache-Control = %q", p, cc)
		}
	}
	if w := doReq(r, http.MethodHead, "/topics/wisdom", nil); w.Code != 200 {
		t.Errorf("HEAD = %d", w.Code)
	}
	if w := doReq(r, http.MethodGet, "/topics/nope", nil); w.Code != 404 || !strings.Contains(w.Body.String(), "Page not found") {
		t.Errorf("unknown topic = %d", w.Code)
	}
	if w := doReq(r, http.MethodGet, "/authors/zeno", nil); w.Code != 404 {
		t.Errorf("author below threshold = %d", w.Code)
	}
	if w := doReq(r, http.MethodGet, "/topics/Wisdom", nil); w.Code != 301 || w.Header().Get("Location") != "/topics/wisdom" {
		t.Errorf("mixed case should redirect, got %d %q", w.Code, w.Header().Get("Location"))
	}
	if ct := doReq(r, http.MethodGet, "/sitemap.xml", nil).Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/xml") {
		t.Errorf("sitemap content type %q", ct)
	}

	// gzip + ETag
	w := doReq(r, http.MethodGet, "/topics/wisdom", map[string]string{"Accept-Encoding": "gzip"})
	if w.Header().Get("Content-Encoding") != "gzip" {
		t.Fatal("expected gzip")
	}
	zr, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(zr)
	if !strings.Contains(string(body), "Stoic Wisdom Quotes") {
		t.Error("gzip body wrong")
	}
	etag := w.Header().Get("ETag")
	if w2 := doReq(r, http.MethodGet, "/topics/wisdom", map[string]string{"If-None-Match": etag, "Accept-Encoding": "gzip"}); w2.Code != 304 {
		t.Errorf("If-None-Match = %d, want 304", w2.Code)
	}
}

func TestSiteCacheTTLAndStaleOnError(t *testing.T) {
	loads := 0
	var loadErr error
	s := &siteCache{
		load: func() ([]siteQuote, error) {
			loads++
			return sampleQuotes(), loadErr
		},
		builder: siteBuilder{tmpl: testTemplates(t), base: "https://example.test"},
		ttl:     time.Hour,
	}
	for i := 0; i < 5; i++ {
		if _, err := s.get(); err != nil {
			t.Fatal(err)
		}
	}
	if loads != 1 {
		t.Fatalf("loaded %d times within the TTL, want 1", loads)
	}
	// expire it and fail the reload: the old snapshot keeps being served
	s.mu.Lock()
	s.snap.builtAt = time.Now().Add(-2 * time.Hour)
	s.mu.Unlock()
	loadErr = errors.New("db down")
	snap, err := s.get()
	if err != nil || snap == nil || snap.pages["/"] == nil {
		t.Fatalf("expected stale snapshot, got %v %v", snap, err)
	}
	if _, err := s.get(); err != nil || loads != 2 {
		t.Fatalf("failed reload should back off for a minute (loads=%d)", loads)
	}
	// no snapshot yet + failing DB => 503
	s2 := &siteCache{load: func() ([]siteQuote, error) { return nil, errors.New("down") }, builder: siteBuilder{tmpl: testTemplates(t), base: "x"}, ttl: time.Hour}
	r2 := gin.New()
	registerSiteRoutes(r2, s2)
	if w := doReq(r2, http.MethodGet, "/topics/wisdom", nil); w.Code != 503 || w.Header().Get("Retry-After") == "" {
		t.Errorf("no snapshot + db error = %d", w.Code)
	}
	if w := doReq(r2, http.MethodGet, "/robots.txt", nil); w.Code != 200 {
		t.Errorf("robots.txt must not need the database, got %d", w.Code)
	}
}

func TestEmptyDatabaseStillRenders(t *testing.T) {
	r, _ := newSiteTestRouter(t, nil)
	for _, p := range []string{"/", "/topics", "/authors", "/topics/wisdom", "/sitemap.xml"} {
		if w := doReq(r, http.MethodGet, p, nil); w.Code != 200 {
			t.Errorf("GET %s with no quotes = %d", p, w.Code)
		}
	}
}

func TestLoadSiteQuotes(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectQuery(`FROM quotes WHERE approved = true`).WillReturnRows(sqlmock.NewRows([]string{"id", "text", "author", "classification", "likes"}).
		AddRow(1, "  A quote  ", "Unknown Author", "Philsophy", 3).
		AddRow(2, "   ", "Seneca", "wisdom", 1).
		AddRow(3, "Another", nil, "WISDOM ", nil).
		AddRow(4, "Real", " Seneca ", "wisdom", 7))
	qs, err := loadSiteQuotes(db)
	if err != nil {
		t.Fatal(err)
	}
	if len(qs) != 3 {
		t.Fatalf("got %d quotes, want 3 (blank text dropped)", len(qs))
	}
	if qs[0].Text != "A quote" || qs[0].Author != "" || qs[0].Topic != "philosophy" {
		t.Errorf("first quote not normalised: %+v", qs[0])
	}
	if qs[1].Author != "" || qs[1].Topic != "wisdom" || qs[1].Likes != 0 {
		t.Errorf("null author/likes not handled: %+v", qs[1])
	}
	if qs[2].Author != "Seneca" {
		t.Errorf("author not trimmed: %+v", qs[2])
	}
}

// Registering the site next to the API routes must not clash (gin panics on a
// conflicting route) and must leave the API's behaviour alone.
func TestSiteRoutesCoexistWithAPI(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("ADMIN_USERNAME", "a")
	t.Setenv("ADMIN_PASSWORD", "b")
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tmpl := testTemplates(t)
	r := gin.New()
	r.SetHTMLTemplate(tmpl)
	r.Use(RateLimitMiddleware(NewRateLimiter(60, time.Minute)))
	SetupFavicons(r)
	SetupQuoteRoutes(r, db)
	SetupFeedbackRoutes(r, db)
	AdminRoutes(r, db)
	s := newSiteCache(db, tmpl)
	registerSiteRoutes(r, s)

	mock.ExpectQuery(`SELECT COUNT`).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(574))
	w := doReq(r, http.MethodGet, "/quotes/count", map[string]string{"Accept": "application/json"})
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"count": 574`) {
		t.Errorf("/quotes/count = %d %s", w.Code, w.Body.String())
	}
	if w := doReq(r, http.MethodGet, "/admin", nil); w.Code != http.StatusUnauthorized {
		t.Errorf("/admin without auth = %d", w.Code)
	}
}

func TestRateLimitSkipsPublicSitePaths(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(RateLimitMiddleware(NewRateLimiter(60, time.Minute)))
	ok := func(c *gin.Context) { c.String(200, "ok") }
	r.GET("/topics/:slug", ok)
	r.GET("/quotes/count", ok)
	r.POST("/topics/:slug", ok)
	bot := map[string]string{"X-Forwarded-For": "66.249.66.1"}

	for i := 0; i < 200; i++ {
		if w := doReq(r, http.MethodGet, "/topics/wisdom", bot); w.Code != 200 {
			t.Fatalf("crawler request %d got %d", i, w.Code)
		}
	}
	// the API is still limited, and the page requests above did not eat its budget
	for i := 0; i < 60; i++ {
		if w := doReq(r, http.MethodGet, "/quotes/count", bot); w.Code != 200 {
			t.Fatalf("api request %d got %d", i, w.Code)
		}
	}
	if w := doReq(r, http.MethodGet, "/quotes/count", bot); w.Code != 429 {
		t.Errorf("api request 61 got %d, want 429", w.Code)
	}
	// only GET/HEAD are exempt
	for i := 0; i < 61; i++ {
		req := httptest.NewRequest(http.MethodPost, "/topics/x", nil)
		req.Header.Set("X-Forwarded-For", "1.2.3.4")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if i == 60 && w.Code != 429 {
			t.Errorf("POST to a site path should stay limited, got %d", w.Code)
		}
	}
	for _, p := range []string{"/quotes", "/quotes/1", "/quotes/random", "/categories", "/admin", "/feedback", "/quotes/submissions"} {
		if isPublicSitePath("GET", p) {
			t.Errorf("%s must not be exempt from the rate limit", p)
		}
	}
}
