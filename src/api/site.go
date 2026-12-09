package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha1"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html/template"
	"log"
	"math/rand"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/gin-gonic/gin"
	"golang.org/x/text/unicode/norm"
)

// This file serves the public Quote Droplet website: the home page, topic
// (category) pages, author pages, sitemap.xml, robots.txt and llms.txt. All of
// it is rendered from the approved quotes in the database, kept in memory for
// siteCacheTTL, and served on new paths only. The JSON API the apps use is not
// touched.

const siteCacheTTL = time.Hour

// siteURL returns the canonical origin without a trailing slash.
func siteURL() string {
	if v := strings.TrimRight(strings.TrimSpace(os.Getenv("SITE_URL")), "/"); v != "" {
		return v
	}
	return defaultSiteURL
}

// ---------------------------------------------------------------------------
// Quote data

// siteQuote is an approved quote as the website sees it.
type siteQuote struct {
	ID     int
	Text   string
	Author string // "" when unknown
	Topic  string // normalised classification
	Likes  int
}

// cleanAuthor returns "" for the placeholders the database uses for "no author".
func cleanAuthor(a string) string {
	a = strings.TrimSpace(a)
	switch strings.ToLower(a) {
	case "", "unknown author", "unknown", "null":
		return ""
	}
	return a
}

// slugify makes a URL slug: accents stripped, lower case, dashes between words.
func slugify(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range norm.NFD.String(s) {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		r = unicode.ToLower(r)
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
		} else {
			dash = true
		}
	}
	return b.String()
}

// loadSiteQuotes reads every approved quote.
func loadSiteQuotes(db *sql.DB) ([]siteQuote, error) {
	if db == nil {
		return nil, nil
	}
	rows, err := db.Query("SELECT id, text, author, classification, likes FROM quotes WHERE approved = true")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []siteQuote
	seen := map[int]bool{}
	for rows.Next() {
		var id int
		var text string
		var author, class sql.NullString
		var likes sql.NullInt64
		if err := rows.Scan(&id, &text, &author, &class, &likes); err != nil {
			return nil, err
		}
		text = strings.TrimSpace(text)
		if text == "" || seen[id] {
			continue
		}
		seen[id] = true
		topic := strings.ToLower(strings.TrimSpace(class.String))
		if fixed, ok := categoryFixes[topic]; ok {
			topic = fixed
		}
		out = append(out, siteQuote{ID: id, Text: text, Author: cleanAuthor(author.String), Topic: topic, Likes: int(likes.Int64)})
	}
	return out, rows.Err()
}

func sortByLikes(qs []siteQuote) {
	sort.SliceStable(qs, func(i, j int) bool {
		if qs[i].Likes != qs[j].Likes {
			return qs[i].Likes > qs[j].Likes
		}
		return qs[i].ID < qs[j].ID
	})
}

type authorGroup struct {
	Slug   string
	Name   string
	Quotes []siteQuote
}

// groupAuthors returns authors with at least minAuthorQuotes quotes, most
// quotes first. Spelling variants that slugify the same are merged, using the
// most common spelling as the name.
func groupAuthors(quotes []siteQuote) []authorGroup {
	type acc struct {
		quotes   []siteQuote
		spelling map[string]int
	}
	groups := map[string]*acc{}
	for _, q := range quotes {
		if q.Author == "" {
			continue
		}
		slug := slugify(q.Author)
		if slug == "" {
			continue
		}
		g := groups[slug]
		if g == nil {
			g = &acc{spelling: map[string]int{}}
			groups[slug] = g
		}
		g.quotes = append(g.quotes, q)
		g.spelling[q.Author]++
	}
	var out []authorGroup
	for slug, g := range groups {
		if len(g.quotes) < minAuthorQuotes {
			continue
		}
		name, best := "", 0
		for n, c := range g.spelling {
			if c > best || (c == best && n < name) {
				name, best = n, c
			}
		}
		sortByLikes(g.quotes)
		out = append(out, authorGroup{Slug: slug, Name: name, Quotes: g.quotes})
	}
	sort.Slice(out, func(i, j int) bool {
		if len(out[i].Quotes) != len(out[j].Quotes) {
			return len(out[i].Quotes) > len(out[j].Quotes)
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// ---------------------------------------------------------------------------
// View models

type seoMeta struct {
	Title       string
	Description string
	Canonical   string
	OGType      string
	Image       string
	Robots      string
	JSONLD      template.HTML // a complete <script type="application/ld+json"> element
}

type link struct {
	Href  string
	Label string
	Count int
}

type quoteView struct {
	ID         int
	Text       string
	Author     string
	AuthorHref string // "" when the author has no page
	TopicLabel string
	TopicHref  string
}

type ctaData struct {
	Heading     string
	AppStoreURL string
	BadgeURL    string
}

type pageData struct {
	Meta        seoMeta
	Nav         string
	SiteURL     string
	AppStoreURL string
	BadgeURL    string
	GithubURL   string
	Total       int

	H1             string
	Intro          string
	Crumbs         []link
	Quotes         []quoteView
	Related        []link
	RelatedHeading string
	CTATop         ctaData
	CTABottom      ctaData

	// home
	Topics     []link
	Authors    []link
	FAQs       []faqItem
	Features   []featureItem
	IOSShots   []string
	MacShots   []string
	HeroText   string
	HeroAuthor string
	SeedJSON   template.HTML
}

func cta(heading string) ctaData {
	return ctaData{Heading: heading, AppStoreURL: appStoreURL, BadgeURL: appStoreBadge}
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return strings.TrimSpace(string(r[:max-1])) + "…"
}

func joinNames(names []string) string {
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// topAuthorNames returns the n most frequent authors among quotes.
func topAuthorNames(quotes []siteQuote, n int) []string {
	counts := map[string]int{}
	for _, q := range quotes {
		if q.Author != "" {
			counts[q.Author]++
		}
	}
	names := make([]string, 0, len(counts))
	for name := range counts {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		if counts[names[i]] != counts[names[j]] {
			return counts[names[i]] > counts[names[j]]
		}
		return names[i] < names[j]
	})
	if len(names) > n {
		names = names[:n]
	}
	return names
}

func jsonLDTag(v interface{}) template.HTML {
	// json.Marshal escapes <, > and & so the payload cannot close the script tag.
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return template.HTML(`<script type="application/ld+json">` + string(b) + `</script>`)
}

type obj = map[string]interface{}

func quotationItems(quotes []siteQuote, fallbackAuthor string) []obj {
	items := make([]obj, 0, len(quotes))
	for i, q := range quotes {
		quotation := obj{"@type": "Quotation", "text": q.Text, "inLanguage": "en"}
		name := q.Author
		if name == "" {
			name = fallbackAuthor
		}
		if name != "" {
			quotation["creator"] = obj{"@type": "Person", "name": name}
		}
		items = append(items, obj{"@type": "ListItem", "position": i + 1, "item": quotation})
	}
	return items
}

func breadcrumbLD(base string, crumbs ...link) obj {
	items := make([]obj, 0, len(crumbs))
	for i, c := range crumbs {
		items = append(items, obj{"@type": "ListItem", "position": i + 1, "name": c.Label, "item": base + c.Href})
	}
	return obj{"@type": "BreadcrumbList", "itemListElement": items}
}

// ---------------------------------------------------------------------------
// Snapshot: every page rendered once, kept in memory

type cachedPage struct {
	ctype  string
	body   []byte
	gz     []byte
	hash   string
	etag   string
	etagGz string
}

func newCachedPage(ctype string, body []byte) *cachedPage {
	sum := sha1.Sum(body)
	hash := hex.EncodeToString(sum[:8])
	p := &cachedPage{ctype: ctype, body: body, hash: hash, etag: `"` + hash + `"`, etagGz: `"` + hash + `-gz"`}
	var buf bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if _, err := zw.Write(body); err == nil && zw.Close() == nil && buf.Len() < len(body) {
		p.gz = buf.Bytes()
	}
	return p
}

type siteSnapshot struct {
	builtAt  time.Time
	pages    map[string]*cachedPage // keyed by path, e.g. "/topics/wisdom"
	notFound *cachedPage
	// lower-cased path -> canonical path, to redirect /topics/Wisdom to /topics/wisdom
	paths map[string]string
}

const (
	htmlType = "text/html; charset=utf-8"
	xmlType  = "application/xml; charset=utf-8"
	textType = "text/plain; charset=utf-8"
)

// siteBuilder renders pages from quotes with the app's parsed templates.
type siteBuilder struct {
	tmpl *template.Template
	base string
}

func (b siteBuilder) render(name string, data pageData) ([]byte, error) {
	var buf bytes.Buffer
	if err := b.tmpl.ExecuteTemplate(&buf, name, data); err != nil {
		return nil, fmt.Errorf("render %s: %w", name, err)
	}
	return buf.Bytes(), nil
}

func (b siteBuilder) baseData(nav string, meta seoMeta, total int) pageData {
	if meta.OGType == "" {
		meta.OGType = "website"
	}
	meta.Image = b.base + "/templates/images/droplet-icon.jpg"
	return pageData{
		Meta: meta, Nav: nav, SiteURL: b.base, AppStoreURL: appStoreURL, BadgeURL: appStoreBadge,
		GithubURL: githubURL, Total: total,
	}
}

// build renders every page for the given quotes.
func (b siteBuilder) build(quotes []siteQuote, now time.Time) (*siteSnapshot, error) {
	snap := &siteSnapshot{builtAt: now, pages: map[string]*cachedPage{}, paths: map[string]string{}}
	put := func(path, name string, data pageData) error {
		body, err := b.render(name, data)
		if err != nil {
			return err
		}
		snap.pages[path] = newCachedPage(htmlType, body)
		snap.paths[strings.ToLower(path)] = path
		return nil
	}

	byTopic := map[string][]siteQuote{}
	for _, q := range quotes {
		byTopic[q.Topic] = append(byTopic[q.Topic], q)
	}
	for k := range byTopic {
		sortByLikes(byTopic[k])
	}
	authors := groupAuthors(quotes)
	authorSlugByName := map[string]string{} // any spelling -> slug of the author's page
	for _, a := range authors {
		for _, q := range a.Quotes {
			authorSlugByName[q.Author] = a.Slug
		}
	}
	topicByslug := map[string]topicDef{}
	topicLinks := make([]link, 0, len(topicDefs))
	for _, t := range topicDefs {
		topicByslug[t.Slug] = t
		topicLinks = append(topicLinks, link{Href: "/topics/" + t.Slug, Label: t.H1, Count: len(byTopic[t.Slug])})
	}
	total := len(quotes)
	authorLinks := make([]link, 0, len(authors))
	for _, a := range authors {
		authorLinks = append(authorLinks, link{Href: "/authors/" + a.Slug, Label: a.Name, Count: len(a.Quotes)})
	}

	// --- Home
	{
		topAuthors := authorLinks
		if len(topAuthors) > 12 {
			topAuthors = topAuthors[:12]
		}
		var short []siteQuote
		for _, q := range quotes {
			if len([]rune(q.Text)) <= 160 {
				short = append(short, q)
			}
		}
		rand.Shuffle(len(short), func(i, j int) { short[i], short[j] = short[j], short[i] })
		if len(short) > 30 {
			short = short[:30]
		}
		seeds := make([]obj, 0, len(short))
		for _, q := range short {
			seeds = append(seeds, obj{"text": q.Text, "author": q.Author})
		}
		seedJSON := template.HTML("")
		heroText, heroAuthor := "The best way out is always through.", "Robert Frost"
		if len(short) > 0 {
			heroText, heroAuthor = short[0].Text, short[0].Author
			sb, _ := json.Marshal(seeds)
			seedJSON = template.HTML(`<script type="application/json" id="seedQuotes">` + string(sb) + `</script>`)
		}

		faqLD := make([]obj, 0, len(homeFAQs))
		for _, f := range homeFAQs {
			faqLD = append(faqLD, obj{"@type": "Question", "name": f.Question, "acceptedAnswer": obj{"@type": "Answer", "text": f.Answer}})
		}
		var shots []string
		for _, s := range append(append([]string{}, iosScreenshots...), macScreenshots...) {
			shots = append(shots, b.base+"/templates/images/screenshots/"+s+".jpg")
		}
		logo := b.base + "/templates/images/droplet-icon.jpg"
		ld := obj{"@context": "https://schema.org", "@graph": []obj{
			{"@type": "Organization", "@id": b.base + "/#organization", "name": "Quote Droplet", "url": b.base, "logo": logo, "sameAs": []string{githubURL, appStoreURL}},
			{"@type": "WebSite", "@id": b.base + "/#website", "name": "Quote Droplet", "url": b.base, "inLanguage": "en", "publisher": obj{"@id": b.base + "/#organization"}},
			{"@type": "MobileApplication", "@id": b.base + "/#app", "name": "Quote Droplet: Daily Quotes", "alternateName": "Quote Droplet",
				"description": homeDesc, "applicationCategory": "LifestyleApplication", "operatingSystem": "iOS, iPadOS, macOS",
				"url": b.base, "downloadUrl": appStoreURL, "installUrl": appStoreURL, "image": logo, "screenshot": shots,
				"featureList": appFeatureList, "offers": obj{"@type": "Offer", "price": "0", "priceCurrency": "USD"},
				"author": obj{"@id": b.base + "/#organization"}, "publisher": obj{"@id": b.base + "/#organization"}},
			{"@type": "FAQPage", "@id": b.base + "/#faq", "mainEntity": faqLD},
		}}
		d := b.baseData("home", seoMeta{Title: homeTitle, Description: homeDesc, Canonical: b.base + "/", JSONLD: jsonLDTag(ld)}, total)
		d.Topics, d.Authors, d.FAQs, d.Features = topicLinks, topAuthors, homeFAQs, homeFeatures
		d.IOSShots, d.MacShots = iosScreenshots, macScreenshots
		d.HeroText, d.HeroAuthor, d.SeedJSON = heroText, heroAuthor, seedJSON
		if err := put("/", "index.html.tmpl", d); err != nil {
			return nil, err
		}
	}

	// --- Topic pages
	for _, t := range topicDefs {
		qs := byTopic[t.Slug]
		names := topAuthorNames(qs, 3)
		url := b.base + "/topics/" + t.Slug
		who := ""
		if len(names) > 0 {
			who = " from " + joinNames(names) + " and more"
		}
		count := ""
		if len(qs) > 0 {
			count = strconv.Itoa(len(qs)) + " "
		}
		desc := truncateRunes(fmt.Sprintf("%s%s%s, hand-picked and hand-reviewed. Put them on your iPhone, iPad or Mac home screen with the free Quote Droplet widget.", count, strings.ToLower(t.H1), who), 300)
		title := t.H1
		if len(qs) > 0 {
			title = fmt.Sprintf("%s: %d Hand-Picked Quotes", t.H1, len(qs))
		}
		intro := t.Tagline
		if len(qs) > 0 {
			intro += fmt.Sprintf(" Here are %d hand-picked, hand-reviewed %s quotes", len(qs), t.Adjective)
			if len(names) > 0 {
				intro += ", including ones by " + joinNames(names)
			}
			intro += "."
		}
		views := make([]quoteView, 0, len(qs))
		for _, q := range qs {
			v := quoteView{ID: q.ID, Text: q.Text, Author: q.Author}
			if slug, ok := authorSlugByName[q.Author]; ok && q.Author != "" {
				v.AuthorHref = "/authors/" + slug
			}
			views = append(views, v)
		}
		var related []link
		for _, o := range topicDefs {
			if o.Slug != t.Slug {
				related = append(related, link{Href: "/topics/" + o.Slug, Label: o.H1})
			}
		}
		crumbs := []link{{Href: "/", Label: "Quote Droplet"}, {Href: "/topics", Label: "Topics"}}
		ld := obj{"@context": "https://schema.org", "@graph": []obj{
			{"@type": "CollectionPage", "name": t.H1, "url": url, "description": t.Tagline,
				"isPartOf":   obj{"@type": "WebSite", "url": b.base},
				"mainEntity": obj{"@type": "ItemList", "numberOfItems": len(qs), "itemListElement": quotationItems(qs, "")}},
			breadcrumbLD(b.base, append(append([]link{}, crumbs...), link{Href: "/topics/" + t.Slug, Label: t.H1})...),
		}}
		d := b.baseData("topics", seoMeta{Title: title + " | Quote Droplet", Description: desc, Canonical: url, JSONLD: jsonLDTag(ld)}, total)
		d.H1, d.Intro, d.Crumbs, d.Quotes = t.H1, intro, crumbs, views
		d.Related, d.RelatedHeading = related, "More quote topics"
		d.CTATop, d.CTABottom = cta("Put these quotes on your home screen"), cta("Want a new quote every day?")
		if err := put("/topics/"+t.Slug, "topic.html.tmpl", d); err != nil {
			return nil, err
		}
	}

	// --- Author pages
	for _, a := range authors {
		url := b.base + "/authors/" + a.Slug
		title := fmt.Sprintf("%s Quotes: %d Hand-Picked Quotes", a.Name, len(a.Quotes))
		desc := truncateRunes(fmt.Sprintf("%d %s quotes, including \"%s\" Put them on your iPhone, iPad or Mac home screen with the free Quote Droplet widget.", len(a.Quotes), a.Name, truncateRunes(a.Quotes[0].Text, 90)), 300)
		views := make([]quoteView, 0, len(a.Quotes))
		seenTopic := map[string]bool{}
		for _, q := range a.Quotes {
			v := quoteView{ID: q.ID, Text: q.Text}
			if t, ok := topicByslug[q.Topic]; ok {
				v.TopicLabel, v.TopicHref = t.H1, "/topics/"+t.Slug
				seenTopic[t.Slug] = true
			}
			views = append(views, v)
		}
		var related []link
		for _, t := range topicDefs {
			if seenTopic[t.Slug] {
				related = append(related, link{Href: "/topics/" + t.Slug, Label: t.H1})
			}
		}
		crumbs := []link{{Href: "/", Label: "Quote Droplet"}, {Href: "/authors", Label: "Authors"}}
		ld := obj{"@context": "https://schema.org", "@graph": []obj{
			{"@type": "CollectionPage", "name": a.Name + " Quotes", "url": url, "about": obj{"@type": "Person", "name": a.Name},
				"isPartOf":   obj{"@type": "WebSite", "url": b.base},
				"mainEntity": obj{"@type": "ItemList", "numberOfItems": len(a.Quotes), "itemListElement": quotationItems(a.Quotes, a.Name)}},
			breadcrumbLD(b.base, append(append([]link{}, crumbs...), link{Href: "/authors/" + a.Slug, Label: a.Name + " Quotes"})...),
		}}
		d := b.baseData("authors", seoMeta{Title: title + " | Quote Droplet", Description: desc, Canonical: url, JSONLD: jsonLDTag(ld)}, total)
		d.H1 = a.Name + " Quotes"
		d.Intro = fmt.Sprintf("%d hand-picked, hand-reviewed quotes by %s from the Quote Droplet collection. Save your favorites and show them in a widget on your home screen.", len(a.Quotes), a.Name)
		d.Crumbs, d.Quotes, d.Related, d.RelatedHeading = crumbs, views, related, "Related quote topics"
		d.CTATop, d.CTABottom = cta("Put these quotes on your home screen"), cta("Want a new quote every day?")
		if err := put("/authors/"+a.Slug, "author.html.tmpl", d); err != nil {
			return nil, err
		}
	}

	// --- Topic and author indexes
	{
		items := make([]obj, 0, len(topicLinks))
		for i, t := range topicLinks {
			items = append(items, obj{"@type": "ListItem", "position": i + 1, "name": t.Label, "url": b.base + t.Href})
		}
		ld := obj{"@context": "https://schema.org", "@type": "CollectionPage", "name": "Quotes by Topic", "url": b.base + "/topics",
			"isPartOf": obj{"@type": "WebSite", "url": b.base}, "mainEntity": obj{"@type": "ItemList", "itemListElement": items}}
		d := b.baseData("topics", seoMeta{Title: "Quotes by Topic: Wisdom, Motivation, Discipline & More | Quote Droplet",
			Description: "Browse hand-picked quotes by topic: wisdom, motivation, discipline, philosophy, inspiration, upliftment and love, from Marcus Aurelius, Seneca, Epictetus and more.",
			Canonical:   b.base + "/topics", JSONLD: jsonLDTag(ld)}, total)
		d.H1 = "Quotes by Topic"
		d.Intro = "Browse the Quote Droplet collection by topic. Every quote is hand-picked and hand-reviewed, and you can put any of them on your iPhone, iPad or Mac home screen with the app."
		d.Crumbs = []link{{Href: "/", Label: "Quote Droplet"}}
		d.Topics = topicLinks
		d.Related, d.RelatedHeading = []link{{Href: "/authors", Label: "Browse quotes by author"}}, "Looking for a person?"
		d.CTATop, d.CTABottom = cta("Put these quotes on your home screen"), cta("Get Quote Droplet")
		if err := put("/topics", "topics.html.tmpl", d); err != nil {
			return nil, err
		}
	}
	{
		items := make([]obj, 0, len(authorLinks))
		for i, a := range authorLinks {
			items = append(items, obj{"@type": "ListItem", "position": i + 1, "name": a.Label + " Quotes", "url": b.base + a.Href})
		}
		ld := obj{"@context": "https://schema.org", "@type": "CollectionPage", "name": "Quotes by Author", "url": b.base + "/authors",
			"isPartOf": obj{"@type": "WebSite", "url": b.base}, "mainEntity": obj{"@type": "ItemList", "itemListElement": items}}
		d := b.baseData("authors", seoMeta{Title: "Quotes by Author: Seneca, Marcus Aurelius, Epictetus & More | Quote Droplet",
			Description: "Browse hand-picked quotes by author, including Seneca, Epictetus, Marcus Aurelius, Confucius and more, all in the free Quote Droplet widget app.",
			Canonical:   b.base + "/authors", JSONLD: jsonLDTag(ld)}, total)
		d.H1 = "Quotes by Author"
		d.Intro = "Every author with three or more quotes in the Quote Droplet collection. Pick one to read their quotes, or put them on your home screen with the app."
		d.Crumbs = []link{{Href: "/", Label: "Quote Droplet"}}
		d.Authors = authorLinks
		d.Related, d.RelatedHeading = []link{{Href: "/topics", Label: "Browse quotes by topic"}}, "Looking for a theme?"
		d.CTATop, d.CTABottom = cta("Put these quotes on your home screen"), cta("Get Quote Droplet")
		if err := put("/authors", "authors.html.tmpl", d); err != nil {
			return nil, err
		}
	}

	// --- 404 page, sitemap, llms.txt
	{
		d := b.baseData("", seoMeta{Title: "Page not found | Quote Droplet", Description: "That page does not exist.", Canonical: b.base + "/", Robots: "noindex"}, total)
		d.Topics = topicLinks
		body, err := b.render("notfound.html.tmpl", d)
		if err != nil {
			return nil, err
		}
		snap.notFound = newCachedPage(htmlType, body)
	}
	snap.pages["/sitemap.xml"] = newCachedPage(xmlType, b.sitemap(now, topicLinks, authorLinks))
	snap.pages["/llms.txt"] = newCachedPage(textType, b.llms(topicLinks, authorLinks))
	return snap, nil
}

func xmlEscape(s string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(s))
	return buf.String()
}

func (b siteBuilder) sitemap(now time.Time, topics, authors []link) []byte {
	lastmod := now.UTC().Format("2006-01-02")
	var sb strings.Builder
	sb.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n" + `<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">` + "\n")
	add := func(path, freq, prio string) {
		sb.WriteString("  <url><loc>" + xmlEscape(b.base+path) + "</loc><lastmod>" + lastmod + "</lastmod><changefreq>" + freq + "</changefreq><priority>" + prio + "</priority></url>\n")
	}
	add("/", "weekly", "1.0")
	add("/topics", "weekly", "0.8")
	for _, t := range topics {
		add(t.Href, "weekly", "0.8")
	}
	add("/authors", "weekly", "0.7")
	for _, a := range authors {
		add(a.Href, "weekly", "0.6")
	}
	sb.WriteString("</urlset>\n")
	return []byte(sb.String())
}

func (b siteBuilder) robotsTxt() []byte {
	var sb strings.Builder
	group := func(agent string) {
		sb.WriteString("User-agent: " + agent + "\nAllow: /\nDisallow: /admin\n\n")
	}
	group("*")
	for _, a := range aiCrawlers {
		group(a)
	}
	sb.WriteString("Sitemap: " + b.base + "/sitemap.xml\n")
	return []byte(sb.String())
}

func (b siteBuilder) llms(topics, authors []link) []byte {
	var sb strings.Builder
	w := func(format string, args ...interface{}) { fmt.Fprintf(&sb, format, args...) }
	w("# Quote Droplet\n\n")
	w("> Quote Droplet is a free quote widget and daily quotes app for iPhone, iPad and Mac. It has 570+ hand-picked, hand-reviewed quotes from Marcus Aurelius, Seneca, Epictetus, Confucius, Van Gogh, athletes and poets, in seven categories: wisdom, motivation, discipline, philosophy, inspiration, upliftment and love.\n\n")
	w("## Download\n\n- [Quote Droplet on the App Store](%s): free; one listing for iPhone, iPad and Mac.\n\n", appStoreURL)
	w("## Features\n\n")
	w("- Home screen widgets in small, medium, large and extra-large sizes, with colour palettes or custom colours.\n")
	w("- Choose how often the quote changes; the widget can show a category, your saved quotes or your own custom quotes.\n")
	w("- Daily quote notification at a time you choose.\n")
	w("- A quote feed to scroll instead of social media; search by word or author; like, save and share quotes.\n")
	w("- Community top quotes; submit quotes (approved ones reach every user); private custom quotes.\n")
	w("- Mac: a quote in the menu bar refreshed on your schedule, plus a desktop widget (macOS 14 or later).\n\n")
	w("## Quotes by topic\n\n")
	w("- [All topics](%s/topics)\n", b.base)
	for _, t := range topics {
		w("- [%s](%s%s)\n", t.Label, b.base, t.Href)
	}
	w("\n## Quotes by author\n\n- [All authors](%s/authors)\n", b.base)
	for i, a := range authors {
		if i >= 12 {
			break
		}
		w("- [%s Quotes](%s%s)\n", a.Label, b.base, a.Href)
	}
	w("\n## FAQ\n\n")
	for _, f := range homeFAQs {
		w("**%s**\n%s\n\n", f.Question, f.Answer)
	}
	return []byte(strings.TrimRight(sb.String(), "\n") + "\n")
}

// ---------------------------------------------------------------------------
// Cache and handlers

type siteCache struct {
	load    func() ([]siteQuote, error)
	builder siteBuilder
	ttl     time.Duration

	mu      sync.RWMutex
	snap    *siteSnapshot
	retryAt time.Time
	buildMu sync.Mutex
}

// get returns the current snapshot, rebuilding it when older than the TTL. If a
// rebuild fails the previous snapshot keeps being served and is retried a
// minute later.
func (s *siteCache) get() (*siteSnapshot, error) {
	s.mu.RLock()
	snap := s.snap
	s.mu.RUnlock()
	if snap != nil && time.Since(snap.builtAt) < s.ttl {
		return snap, nil
	}

	s.buildMu.Lock()
	defer s.buildMu.Unlock()
	s.mu.RLock()
	snap, retryAt := s.snap, s.retryAt
	s.mu.RUnlock()
	if snap != nil && (time.Since(snap.builtAt) < s.ttl || time.Now().Before(retryAt)) {
		return snap, nil
	}

	fresh, err := s.rebuild()
	if err != nil {
		log.Printf("site: rebuild failed: %v", err)
		if snap != nil {
			s.mu.Lock()
			s.retryAt = time.Now().Add(time.Minute)
			s.mu.Unlock()
			return snap, nil
		}
		return nil, err
	}
	s.mu.Lock()
	s.snap = fresh
	s.mu.Unlock()
	return fresh, nil
}

func (s *siteCache) rebuild() (*siteSnapshot, error) {
	quotes, err := s.load()
	if err != nil {
		return nil, err
	}
	return s.builder.build(quotes, time.Now())
}

const (
	pageCacheControl   = "public, max-age=3600"
	notFoundCacheCtl   = "public, max-age=300"
	unavailableMessage = "Quotes are temporarily unavailable. Please try again in a minute."
)

func writeCached(c *gin.Context, p *cachedPage, status int, cacheControl string) {
	h := c.Writer.Header()
	h.Set("Cache-Control", cacheControl)
	h.Set("Vary", "Accept-Encoding")
	h.Set("X-Content-Type-Options", "nosniff")
	body, etag := p.body, p.etag
	if p.gz != nil && strings.Contains(c.GetHeader("Accept-Encoding"), "gzip") {
		body, etag = p.gz, p.etagGz
		h.Set("Content-Encoding", "gzip")
	}
	if status == http.StatusOK {
		h.Set("ETag", etag)
		if inm := c.GetHeader("If-None-Match"); inm != "" && strings.Contains(inm, p.hash) {
			c.Status(http.StatusNotModified)
			c.Writer.WriteHeaderNow()
			return
		}
	}
	c.Data(status, p.ctype, body)
}

func (s *siteCache) unavailable(c *gin.Context) {
	c.Header("Retry-After", "60")
	c.String(http.StatusServiceUnavailable, unavailableMessage)
}

func (s *siteCache) pageHandler(path string) gin.HandlerFunc {
	return func(c *gin.Context) {
		snap, err := s.get()
		if err != nil {
			s.unavailable(c)
			return
		}
		writeCached(c, snap.pages[path], http.StatusOK, pageCacheControl)
	}
}

// slugHandler serves /topics/:slug and /authors/:slug.
func (s *siteCache) slugHandler(prefix string) gin.HandlerFunc {
	return func(c *gin.Context) {
		snap, err := s.get()
		if err != nil {
			s.unavailable(c)
			return
		}
		path := prefix + c.Param("slug")
		if p, ok := snap.pages[path]; ok {
			writeCached(c, p, http.StatusOK, pageCacheControl)
			return
		}
		if canon, ok := snap.paths[strings.ToLower(path)]; ok {
			c.Redirect(http.StatusMovedPermanently, canon)
			return
		}
		writeCached(c, snap.notFound, http.StatusNotFound, notFoundCacheCtl)
	}
}

// robotsHandler needs no database, so it always answers.
func (s *siteCache) robotsHandler() gin.HandlerFunc {
	robots := newCachedPage(textType, s.builder.robotsTxt())
	return func(c *gin.Context) {
		writeCached(c, robots, http.StatusOK, pageCacheControl)
	}
}

// registerSiteRoutes adds the public website routes. Everything lives on "/",
// /topics, /authors, /sitemap.xml, /robots.txt and /llms.txt, so the API routes
// the apps use are not affected.
func registerSiteRoutes(r *gin.Engine, s *siteCache) {
	get := func(path string, h gin.HandlerFunc) { r.Match([]string{http.MethodGet, http.MethodHead}, path, h) }
	get("/", s.pageHandler("/"))
	get("/topics", s.pageHandler("/topics"))
	get("/topics/:slug", s.slugHandler("/topics/"))
	get("/authors", s.pageHandler("/authors"))
	get("/authors/:slug", s.slugHandler("/authors/"))
	get("/sitemap.xml", s.pageHandler("/sitemap.xml"))
	get("/llms.txt", s.pageHandler("/llms.txt"))
	get("/robots.txt", s.robotsHandler())
	// Search engine ownership files (Google Search Console).
	for name, body := range siteVerificationFiles {
		body := body
		get("/"+name, func(c *gin.Context) { c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(body)) })
	}
}

// siteVerificationFiles are the files search engines fetch to confirm Daniel owns
// the site. Keep them: removing one un-verifies the property.
var siteVerificationFiles = map[string]string{
	"google141d869a0c5f2030.html": "google-site-verification: google141d869a0c5f2030.html",
}

func newSiteCache(db *sql.DB, tmpl *template.Template) *siteCache {
	return &siteCache{
		load:    func() ([]siteQuote, error) { return loadSiteQuotes(db) },
		builder: siteBuilder{tmpl: tmpl, base: siteURL()},
		ttl:     siteCacheTTL,
	}
}

// SetupSiteRoutes registers the public website and warms its cache.
func SetupSiteRoutes(r *gin.Engine, db *sql.DB, tmpl *template.Template) {
	s := newSiteCache(db, tmpl)
	registerSiteRoutes(r, s)
	// Build once at startup so the first crawler does not wait for it.
	go func() {
		if _, err := s.get(); err != nil {
			log.Printf("site: initial build failed: %v", err)
		}
	}()
}

// isPublicSitePath reports whether a request is for the public website or its
// static files. These are served from memory and are exempt from the API's
// per-IP rate limit so search and AI crawlers are never answered with a 429.
func isPublicSitePath(method, path string) bool {
	if method != http.MethodGet && method != http.MethodHead {
		return false
	}
	switch path {
	case "/", "/topics", "/authors", "/sitemap.xml", "/robots.txt", "/llms.txt", "/favicon.ico", "/favicon":
		return true
	}
	for _, prefix := range []string{"/topics/", "/authors/", "/assets/", "/templates/images/"} {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	return false
}
