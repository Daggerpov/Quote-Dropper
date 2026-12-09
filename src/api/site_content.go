package main

// Static copy for the public Quote Droplet website (home page, topic and author
// pages, llms.txt). Ported from the Quote-Droplet-Landing Next.js site.

const (
	// defaultSiteURL is the canonical origin used in canonical links, Open Graph
	// tags, JSON-LD and the sitemap. Override with the SITE_URL environment
	// variable (for example once a custom domain is attached).
	defaultSiteURL = "https://quotedroplet.up.railway.app"

	appStoreURL   = "https://apps.apple.com/app/id6455084603"
	appStoreBadge = "https://tools.applemediaservices.com/api/badges/download-on-the-app-store/black/en-us?size=250x83&releaseDate=1691884800"
	githubURL     = "https://github.com/Daggerpov/Quote-Droplet-iOS"

	homeTitle = "Quote Droplet: Daily Quote Widget for iPhone, iPad & Mac"
	homeDesc  = "Free quote widget for iPhone, iPad & Mac. 570+ hand-picked quotes from Marcus Aurelius, Seneca, Epictetus & more on your home screen, plus a daily quote notification."

	// minAuthorQuotes is how many approved quotes an author needs to get a page.
	minAuthorQuotes = 3
)

// topicDef describes one of the seven quote categories.
type topicDef struct {
	Slug      string
	H1        string
	Adjective string
	Tagline   string
}

var topicDefs = []topicDef{
	{"wisdom", "Stoic Wisdom Quotes", "wisdom", "Timeless wisdom from Stoics and philosophers, the quotes people come back to when they need perspective."},
	{"motivation", "Motivational Quotes", "motivational", "Motivational quotes to fuel your ambition and get you moving."},
	{"discipline", "Discipline Quotes", "discipline", "Discipline quotes about habits, consistency and doing the work when you do not feel like it."},
	{"philosophy", "Philosophy Quotes", "philosophy", "Philosophy quotes on how to live, think and see the world."},
	{"inspiration", "Inspirational Quotes", "inspirational", "Inspirational quotes from writers, artists, athletes and thinkers."},
	{"upliftment", "Uplifting Quotes", "uplifting", "Uplifting quotes to get you through a hard day."},
	{"love", "Love Quotes", "love", "Love quotes from poets and philosophers."},
}

// categoryFixes folds misspelled classifications into the real one.
var categoryFixes = map[string]string{
	"philsophy": "philosophy",
}

type faqItem struct {
	Question string
	Answer   string
}

var homeFAQs = []faqItem{
	{
		"What is the best quote widget app for iPhone?",
		"Quote Droplet is a free quote widget app for iPhone, iPad and Mac. It has 570+ hand-picked, hand-reviewed quotes from Marcus Aurelius, Seneca, Epictetus, Confucius, Van Gogh, athletes and poets, across seven categories: wisdom, motivation, discipline, philosophy, inspiration, upliftment and love. Its home screen widgets come in small, medium, large and extra-large sizes, with colour palettes (or your own custom colours), a quote that changes as often as you choose, and the option to show one category, your saved quotes or your own custom quotes.",
	},
	{
		"How do I add a quote widget to my iPhone home screen?",
		"Install Quote Droplet from the App Store. Then touch and hold an empty area of your home screen until the apps jiggle, tap Edit (or the + button) in the top-left corner, and tap Add Widget. Find Quote Droplet, swipe to pick a size (small, medium, large or extra-large), tap Add Widget, and tap Done. Open the Quote Droplet app afterwards to choose the colours, how often the quote changes, and which quotes the widget shows.",
	},
	{
		"Can I get a daily quote notification?",
		"Yes. Quote Droplet can send you a daily quote notification at a time you choose.",
	},
	{
		"Does Quote Droplet have Stoic quotes?",
		"Yes. The collection includes quotes from the Stoics Marcus Aurelius, Seneca and Epictetus, alongside Confucius, Van Gogh, athletes and poets. You can browse them in the Wisdom and Philosophy categories, or search the app by word or author.",
	},
	{
		"Is Quote Droplet available on Mac?",
		"Yes. The same App Store listing covers iPhone, iPad and Mac. On Mac, Quote Droplet shows a quote in your menu bar that refreshes on the schedule you pick, and it also offers a desktop widget (macOS 14 or later).",
	},
	{
		"Is Quote Droplet free?",
		"Yes, Quote Droplet is free to download from the App Store.",
	},
	{
		"Can I add my own quotes?",
		"Yes. You can save private custom quotes and show them in your widget, or submit a quote to the community. Approved submissions are added for every Quote Droplet user.",
	},
}

type featureItem struct {
	Title string
	Text  string
}

var homeFeatures = []featureItem{
	{"Home Screen Widgets", "Small, medium, large and extra-large widgets in your choice of colour palettes, or your own. Pick how often the quote changes."},
	{"Daily Quote Notification", "Get a quote delivered at the time you choose."},
	{"Interactive Feed", "Scroll quotes instead of social media. Like, save and share the ones you love."},
	{"Search", "Find the perfect quote by word or author."},
	{"Your Own Quotes", "Keep private custom quotes, or submit quotes to the community. Approved ones reach every user."},
	{"Community Top Quotes", "See which quotes other people like most."},
}

// appFeatureList feeds the MobileApplication JSON-LD.
var appFeatureList = []string{
	"Home screen widgets in small, medium, large and extra-large sizes",
	"Colour palettes or custom colours",
	"Choose how often the quote changes",
	"Widget can show a category, saved quotes or your own custom quotes",
	"Daily quote notification at a time you choose",
	"Quote feed to scroll instead of social media",
	"Search quotes by word or author",
	"Like, save and share quotes",
	"Community top quotes and quote submissions",
	"Mac menu bar quote and desktop widget (macOS 14+)",
}

// screenshot files under /templates/images/screenshots/.
var iosScreenshots = []string{"feed", "search", "appearance", "community", "widget", "saved", "author-quotes", "submission"}
var macScreenshots = []string{"mac-widget", "mac-menu-bar", "mac-notification"}

// aiCrawlers and search bots that robots.txt names explicitly. Each group repeats
// the Disallow rules, because a bot with its own group ignores the "*" group.
var aiCrawlers = []string{
	"GPTBot", "OAI-SearchBot", "ChatGPT-User",
	"ClaudeBot", "Claude-SearchBot", "Claude-User",
	"PerplexityBot", "Perplexity-User",
	"Google-Extended", "Applebot-Extended", "CCBot",
	"Bingbot",
}
