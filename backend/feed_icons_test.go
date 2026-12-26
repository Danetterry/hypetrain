package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

const sampleIcon = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><circle cx="8" cy="8" r="7"/></svg>`

func TestSyndicationIcons(t *testing.T) {
	base, _ := url.Parse("https://feeds.test/news/feed")
	for _, tc := range []struct {
		name, data string
		want       feedIcons
	}{
		{"RSS", `<rss version="2.0"><channel><title>News</title><link>https://site.test/</link><image><url>/logo.png</url></image></channel></rss>`,
			feedIcons{Home: "https://site.test/", Icon: "https://feeds.test/logo.png"}},
		{"Atom", `<feed xmlns="http://www.w3.org/2005/Atom"><title>News</title><icon>small.ico</icon><logo>https://site.test/logo.png</logo></feed>`,
			feedIcons{Favicon: "https://feeds.test/news/small.ico", Icon: "https://site.test/logo.png"}},
		{"JSON Feed", `{"version":"https://jsonfeed.org/version/1.1","title":"News","home_page_url":"/","favicon":"//site.test/small.ico","icon":"/large.png","items":[]}`,
			feedIcons{Home: "https://feeds.test/", Favicon: "https://site.test/small.ico", Icon: "https://feeds.test/large.png"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := readSyndication([]byte(tc.data), base)
			if err != nil || res.icons != tc.want {
				t.Fatalf("got %+v, %v; want %+v", res.icons, err, tc.want)
			}
		})
	}
}

func TestAdapterIconHome(t *testing.T) {
	result := sourceResult{Items: []Item{{URL: ""}, {URL: "https://news.test/post?token=private"}}}
	if home := result.iconHints().Home; home != "https://news.test/" {
		t.Fatal(home)
	}
	result.icons.Home = "https://publisher.test/news/"
	if home := result.iconHints().Home; home != result.icons.Home {
		t.Fatal(home)
	}
}

func TestIconDiscovery(t *testing.T) {
	const ico = "\x00\x00\x01\x00"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/hub":
			fmt.Fprintf(w, `{"home_page_url":"http://%s/site","favicon":"/missing","icon":"/large","items":[]}`, r.Host)
		case "/site":
			io.WriteString(w, `<head><base href="/assets/"><link rel="apple-touch-icon" href="/apple"><link rel="Shortcut ICON" href="small.svg"></head>`)
		case "/assets/small.svg":
			io.WriteString(w, sampleIcon)
		case "/missing":
			w.Header().Set("Content-Type", "image/svg+xml")
			io.WriteString(w, "<html>not an icon</html>")
		case "/large":
			io.WriteString(w, ico+strings.Repeat("x", 256<<10))
		case "/favicon.ico", "/apple":
			io.WriteString(w, ico)
		default:
			t.Errorf("unexpected request: %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	orig := publicClient
	publicClient = srv.Client()
	defer func() { publicClient = orig }()
	ctx := context.Background()
	legacy, _, err := readFeed(ctx, srv.URL, "/hub", nil)
	if err != nil || legacy.icons.Favicon != "/missing" || string(legacy.icons.download(ctx, "direct")) != sampleIcon {
		t.Fatal("expected HTML discovery after invalid legacy feed icons", legacy.icons, err)
	}
	hints := feedIcons{Home: srv.URL, Favicon: "javascript:bad", Icon: "data:image/png,invalid", fromPage: true}
	if got := hints.download(ctx, "direct"); string(got) != ico {
		t.Fatal("expected root favicon", got)
	}
	if got := hints.download(ctx, "fixed:removed"); got != nil {
		t.Fatal("unavailable proxy must not fall back to direct access")
	}
}
