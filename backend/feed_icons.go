package main

import (
	"bytes"
	"context"
	"encoding/xml"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
)

// These are discovery hints, not URLs for the browser. The field names also
// let us read older RSSHub subscriptions directly from their JSON Feed.
type feedIcons struct {
	Home     string `json:"home_page_url"`
	Favicon  string `json:"favicon"`
	Icon     string `json:"icon"`
	fromPage bool
}

// Adapters may omit the homepage. Use the publication's origin, not the
// adapter host or the full article URL (which may contain private parameters).
func (r sourceResult) iconHints() feedIcons {
	h := r.icons
	if home, err := url.Parse(h.Home); err == nil && webURL(home) {
		return h
	}
	for _, item := range r.Items {
		if u, err := url.Parse(item.URL); err == nil && webURL(u) {
			h.Home = absolute(u, "/")
			break
		}
	}
	return h
}

func pageBase(doc *goquery.Document, base *url.URL) *url.URL {
	if ref := absolute(base, doc.Find("base[href]").First().AttrOr("href", "")); ref != "" {
		base, _ = url.Parse(ref)
	}
	return base
}

func pageIcons(doc *goquery.Document, base *url.URL) feedIcons {
	hints := feedIcons{fromPage: true}
	doc.Find("link[rel][href]").EachWithBreak(func(_ int, link *goquery.Selection) bool {
		for _, rel := range strings.Fields(strings.ToLower(link.AttrOr("rel", ""))) {
			switch rel {
			case "icon": // also matches rel="shortcut icon"
				if hints.Favicon == "" {
					hints.Favicon = absolute(base, link.AttrOr("href", ""))
				}
			case "apple-touch-icon", "apple-touch-icon-precomposed":
				if hints.Icon == "" {
					hints.Icon = absolute(base, link.AttrOr("href", ""))
				}
			}
		}
		return hints.Favicon == "" || hints.Icon == ""
	})
	return hints
}

func iconType(data []byte) string {
	if typ := http.DetectContentType(data); strings.HasPrefix(typ, "image/") {
		return typ
	}
	// SVG has no magic number. Don't trust a site's Content-Type (some sites
	// return their HTML front page with status 200 for missing icons).
	dec := xml.NewDecoder(bytes.NewReader(data))
	for {
		tok, err := dec.Token()
		if err != nil {
			return ""
		}
		if root, ok := tok.(xml.StartElement); ok {
			if root.Name.Local == "svg" && (root.Name.Space == "http://www.w3.org/2000/svg" || root.Name.Space == "") {
				return "image/svg+xml"
			}
			return ""
		}
	}
}

// Use the source's public-only client even for feeds from a local adapter.
// A failed lookup must never fail the feed or trigger a direct retry.
func (h feedIcons) download(ctx context.Context, proxy string) []byte {
	c, err := sourceClient(proxy)
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	const limit = 256 << 10
	home, err := url.Parse(h.Home)
	if err != nil || !webURL(home) {
		home = &url.URL{}
	}
	tried := map[string]bool{}
	try := func(refs ...string) []byte {
		for _, ref := range refs {
			address := absolute(home, ref)
			if address == "" || tried[address] || ctx.Err() != nil {
				continue
			}
			tried[address] = true
			data, _, _, err := downloadLimited(ctx, c, address, limit+1)
			if err == nil && len(data) <= limit && iconType(data) != "" {
				return data
			}
		}
		return nil
	}
	if icon := try(h.Favicon, h.Icon); icon != nil || !webURL(home) {
		return icon
	}
	if !h.fromPage {
		// Only the head is needed. Respect redirects and <base href>.
		data, base, mime, err := downloadLimited(ctx, c, home.String(), limit)
		if err == nil {
			home = base
			if doc, err := pageDoc(data, mime); err == nil {
				links := pageIcons(doc, pageBase(doc, base))
				if icon := try(links.Favicon, links.Icon); icon != nil {
					return icon
				}
			}
		}
	}
	return try("/favicon.ico")
}
