

## Public website

The service also serves the Quote Droplet website (the same Go service, no extra deployment):

- `/` home page, `/topics` and `/topics/<category>` (the seven categories), `/authors` and `/authors/<slug>` (authors with 3+ approved quotes)
- `/sitemap.xml`, `/robots.txt`, `/llms.txt`

Pages are rendered from the approved quotes and cached in memory for an hour (`src/api/site.go`). The canonical origin used in links and the sitemap defaults to `https://quotedroplet.up.railway.app`; set `SITE_URL` to change it. GET/HEAD requests to these paths skip the API's per-IP rate limit. The JSON API routes the apps use are unchanged.
