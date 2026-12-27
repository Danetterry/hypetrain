package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/minio/minio-go/v7"
)

const samplePage = `<html><head><title>Газета</title><link rel="icon" href="/icon.svg"><link rel="alternate" type="application/rss+xml" href="/rss"></head>
<body>
<article><h2><a href="/1">Первая статья</a></h2><time datetime="2025-07-01"></time><p>Текст</p><b class="author">Лев</b></article>
<article><h2><a href="/2">Реклама</a></h2></article>
<article><h2><a href="/1">Повтор</a></h2></article>
<div class="card"><i data-url="/1">Рубрика</i><p>Анонс</p></div>
</body></html>`

func mockSourceServer(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/page":
			io.WriteString(w, samplePage)
		case "/icon.svg":
			io.WriteString(w, sampleIcon)
		case "/1":
			io.WriteString(w, `<main><p>Лишнее</p><div class="body"><p>Полный текст</p><p class="ad">Реклама</p></div></main>`)
		case "/rss":
			io.WriteString(w, `<rss version="2.0"><channel><title>Example</title><item><title>News</title><link>/1</link><description>Summary</description></item></channel></rss>`)
		case "/hub":
			if r.URL.Query().Get("format") != "json" || r.URL.Query().Get("lang") != "ru" {
				http.Error(w, "query", 400)
				return
			}
			io.WriteString(w, `{"version":"https://jsonfeed.org/version/1.1","title":"JSON","items":[{"id":"x","url":"https://example.com/3","title":"Third","content_text":"Content"}]}`)
		case "/":
			q := r.URL.Query()
			if q.Get("action") == "list" {
				io.WriteString(w, `{"bridges":{"YoutubeBridge":{"name":"YouTube","status":"active"}}}`)
				return
			}
			if q.Get("action") != "display" || q.Get("bridge") != "YoutubeBridge" || q.Get("format") != "Atom" || q.Get("s") != "a & b" {
				http.Error(w, "parameters", 400)
				return
			}
			io.WriteString(w, `<feed xmlns="http://www.w3.org/2005/Atom"><title>Atom</title><entry><id>x</id><title>Video</title><link href="https://example.org/2"/><summary>Notes</summary></entry></feed>`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	orig := publicClient
	publicClient = server.Client()
	t.Cleanup(func() { publicClient = orig })
	t.Setenv("RSSBRIDGE_URL", server.URL)
	return server
}

func TestSources(t *testing.T) {
	srv := mockSourceServer(t)
	ctx := context.Background()
	sources := []Source{
		{Kind: "feed", URL: srv.URL + "/rss"},
		{Kind: "auto", URL: srv.URL + "/page", Exclude: "реклама"},
		{Kind: "html", URL: srv.URL + "/page", Row: ".card", Link: "i", Attribute: "data-url", Headline: "i", Include: "фото, РУБРИКА", Full: true, Body: ".body", Remove: ".ad"},
		{Kind: "hub", URL: "/hub?lang=ru"},
		{Kind: "bridge", Bridge: "YoutubeBridge", Params: map[string]string{"s": "a & b"}},
	}
	for i, s := range sources {
		if err := s.validate(); err != nil {
			t.Fatal(err)
		}
		res, err := s.read(ctx, srv.URL)
		if err != nil || len(res.Items) != 1 {
			t.Fatalf("%s %+v %v", s.Kind, res, err)
		}
		it := res.Items[0]
		if err := s.enrich(ctx, &it); err != nil {
			t.Fatal(err)
		}
		if it.Text() != []string{"Summary", "Текст", "Полный текст", "Content", "Notes"}[i] {
			t.Fatal(s.Kind, it)
		}
		if i < 3 && it.URL != srv.URL+"/1" {
			t.Fatal(it)
		}
		if i == 1 && (len(res.Choices) != 1 || res.Choices[0].Route != srv.URL+"/rss" || it.Author() != "Лев" || it.DatePublished != "2025-07-01T00:00:00Z") {
			t.Fatal(res)
		}
	}
	w := httptest.NewRecorder()
	bridgeCatalog(w, httptest.NewRequest("GET", "/api/bridges", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "YoutubeBridge") {
		t.Fatal(w.Body.String())
	}
}

func TestSourceValidation(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "::1", "169.254.169.254", "10.0.0.1", "::ffff:192.168.1.5", "100.64.0.1", "fc00::1"} {
		if publicIP(net.ParseIP(ip)) {
			t.Fatal(ip)
		}
	}
	for _, bad := range []Source{{Kind: "html", URL: "https://example.org", Row: "["}, {Kind: "hub", URL: "//example.org"}, {Kind: "auto", URL: "file:///tmp/test"}, {Kind: "bridge", Bridge: "demo&x"}, {Kind: "feed", URL: "http://a", Limit: -1}} {
		if bad.validate() == nil {
			t.Fatal(bad)
		}
	}
	base, _ := url.Parse("https://example.org/base")
	if absolute(base, "javascript:hello") != "" || absolute(base, "/news") != "https://example.org/news" {
		t.Fatal("link resolution")
	}
	_, _, _, err := downloadSource(context.Background(), publicClient, "http://127.0.0.1/")
	if err == nil || !strings.Contains(err.Error(), "публичный") {
		t.Fatalf("expected restricted destination: %v", err)
	}
}

// Called inside TestIntegration's temporary PostgreSQL schema.
func exerciseSourcePipeline(t *testing.T, db *pgxpool.Pool) {
	srv := mockSourceServer(t)
	ctx := context.Background()
	var stored sync.Map
	var reads atomic.Int32
	objects := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			reads.Add(1)
			raw, ok := stored.Load(r.URL.Path)
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("ETag", `"test"`)
			w.Header().Set("Last-Modified", time.Now().UTC().Format(http.TimeFormat))
			w.Header().Set("Content-Type", "application/json")
			w.Write(raw.([]byte))
			return
		}
		if r.Method != "PUT" {
			t.Errorf("unexpected object request: %s", r.Method)
		}
		var body io.Reader = r.Body
		// MinIO's SDK can wrap a PUT in the S3 streaming chunk format.
		if r.Header.Get("X-Amz-Decoded-Content-Length") != "" {
			body = httputil.NewChunkedReader(body)
		}
		data, err := io.ReadAll(body)
		if err != nil || !json.Valid(data) {
			t.Errorf("invalid mock object: %v", err)
			w.WriteHeader(400)
			return
		}
		if !strings.Contains(string(data), "Полный текст") {
			t.Error("missing full text", string(data))
		}
		stored.Store(r.URL.Path, data)
		w.Header().Set("ETag", "test")
	}))
	defer objects.Close()
	c, err := minio.New(strings.TrimPrefix(objects.URL, "http://"), &minio.Options{Region: "us-east-1"})
	if err != nil {
		t.Fatal(err)
	}
	p := &Pipeline{db: db, st: &Store{c: c, bucket: "articles"}}
	mux := routes(db, p.st, p)
	request := func(method, path, body string, code int) string {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, "/api/feeds"+path, strings.NewReader(body)))
		if w.Code != code {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	source := fmt.Sprintf(`{"kind":"html","url":"%s/page","name":"Газета","row":"article","full":true,"body":".body","remove":".ad","limit":1}`, srv.URL)
	if !strings.Contains(request("POST", "/preview", source, 200), "Полный текст") {
		t.Fatal("preview incomplete")
	}
	payload := `{"folder":" Новости ","source":` + source + `}`
	request("POST", "", payload, 204)
	request("POST", "", payload, 409)
	request("POST", "", `{"route":"/hub?lang=ru"}`, 204)
	if _, err = db.Exec(ctx, "DELETE FROM feeds WHERE route NOT LIKE '%#html-%'"); err != nil {
		t.Fatal(err)
	}
	if p.fetchAll(ctx, Config{}) != 1 || p.fetchAll(ctx, Config{}) != 0 {
		t.Fatal("ingestion or deduplication failed")
	}
	var raw []byte
	var msg, title string
	if err = db.QueryRow(ctx, "SELECT source,last_error,title FROM feeds").Scan(&raw, &msg, &title); err != nil {
		t.Fatal(err)
	}
	var s Source
	if json.Unmarshal(raw, &s) != nil || s.Body != ".body" || msg != "" || title != "Газета" {
		t.Fatal(string(raw), msg, title)
	}
	var feeds []Feed
	if err := json.Unmarshal([]byte(request("GET", "", "", 200)), &feeds); err != nil || len(feeds) != 1 || feeds[0].Source == nil || feeds[0].Source.Body != ".body" {
		t.Fatal("missing editor settings", feeds, err)
	}
	if feeds[0].Folder != "Новости" {
		t.Fatal("folder not saved", feeds)
	}
	path := fmt.Sprintf("/%d", feeds[0].ID)
	if !strings.HasPrefix(feeds[0].IconURL, "/api/feeds"+path+"/icon?v=") {
		t.Fatal("missing local icon URL", feeds[0])
	}
	icon := httptest.NewRecorder()
	mux.ServeHTTP(icon, httptest.NewRequest("GET", feeds[0].IconURL, nil))
	if icon.Code != 200 || icon.Body.String() != sampleIcon || icon.Header().Get("Content-Type") != "image/svg+xml" || !strings.Contains(icon.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatal("unexpected icon response", icon)
	}
	var cached bool
	if err := db.QueryRow(ctx, "SELECT icon_checked_at < last_fetched FROM feeds").Scan(&cached); err != nil || !cached {
		t.Fatal("second fetch must reuse cached icon", err)
	}
	request("PATCH", path, `{}`, 400)
	request("PATCH", path, `{"folder":"`+strings.Repeat("я", 81)+`"}`, 400)
	request("PATCH", path, `{"folder":"Наука//Космос"}`, 400)
	request("PATCH", path, `{"folder":" Наука / Космос / Новости "}`, 204)
	for query, want := range map[string]int{"folder=": 0, "folder=" + url.QueryEscape("Наука"): 1,
		"folder=" + url.QueryEscape("Наука/Космос"):         1,
		"folder=" + url.QueryEscape("Наука/Космос/Новости"): 1,
		"folder=" + url.QueryEscape("Наука/Кос"):            0,
		"folder=" + url.QueryEscape("Наука/Космос_%"):       0, fmt.Sprintf("feed_id=%d", feeds[0].ID): 1} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/articles?"+query, nil))
		var articles []Article
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &articles) != nil || len(articles) != want {
			t.Fatalf("%s: %s", query, w.Body.String())
		}
	}

	folderRequest := func(method, body string, code int) string {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, "/api/folders", strings.NewReader(body)))
		if w.Code != code {
			t.Fatalf("%s folders: %d %s", method, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	folderRequest("POST", `{"path":"Наука/Космос/Пустая"}`, 204)
	folderRequest("POST", `{"path":"Наука/Космосфера"}`, 204)
	folderRequest("PATCH", `{"path":"Наука/Космос","name":"а/б"}`, 400)
	folderRequest("PATCH", `{"path":"Наука/Космос","name":"Космосфера"}`, 409)
	folderRequest("PATCH", `{"path":"Наука/Космос","name":" Мир "}`, 204)
	result := folderRequest("GET", "", 200)
	if !strings.Contains(result, `"Наука/Мир/Пустая"`) || !strings.Contains(result, `"Наука/Космосфера"`) || strings.Contains(result, `"Наука/Космос"`) {
		t.Fatal(result)
	}
	folderRequest("PATCH", `{"path":"Наука/Космос","name":"Мир"}`, 404)
	request("PUT", "/-1", payload, 404)
	request("PUT", path, `{"source":{"kind":"html"}}`, 400)
	request("POST", "", `{"route":"/other"}`, 204)
	request("PUT", path, `{"source":{"kind":"hub","url":"/other"}}`, 409)
	updated := strings.Replace(strings.Replace(payload, "Газета", "Журнал", 1), `"article"`, `".card"`, 1)
	request("PUT", path, strings.Replace(updated, `"folder":" Новости ",`, "", 1), 204)
	if err := json.Unmarshal([]byte(request("GET", "", "", 200)), &feeds); err != nil || len(feeds) != 2 || feeds[0].Folder != "Наука/Мир/Новости" || feeds[0].Title != "Журнал" || feeds[0].Source == nil || feeds[0].Source.Row != ".card" || feeds[0].Articles != 1 || feeds[0].Route != feeds[0].Source.route() {
		t.Fatal("feed edit failed", feeds, err)
	}
	request("GET", path+"/icon", "", 404) // changing the route invalidates the previous icon

	// Open the ingested object through the real reader endpoint, move its entire
	// branch, and repeat the startup migration with a populated schema.
	var articleID int64
	if err := db.QueryRow(ctx, "SELECT id FROM articles WHERE feed_id=$1", feeds[0].ID).Scan(&articleID); err != nil {
		t.Fatal(err)
	}
	open := func() {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", fmt.Sprintf("/api/articles/%d", articleID), nil))
		var detail struct {
			Article Article
			Item    Item
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &detail) != nil || detail.Article.ID != articleID ||
			detail.Article.FeedID == nil || *detail.Article.FeedID != feeds[0].ID || !strings.Contains(detail.Item.Text(), "Полный текст") {
			t.Fatal("article identity or text changed", w.Code, w.Body)
		}
	}
	open()
	tree, err := readFolderTree(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	move := fmt.Sprintf(`{"path":"Наука/Мир","parent":"","before":"Наука","revision":"%s"}`, tree.Revision)
	var saved folderTreeState
	if err := json.Unmarshal([]byte(folderRequest("PUT", move, 200)), &saved); err != nil {
		t.Fatal(err)
	}
	folderRequest("PUT", move, 409)
	if err := migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	after, err := readFolderTree(ctx, db)
	if err != nil || after.Revision != saved.Revision || len(after.Paths) < 2 || after.Paths[0] != "Мир" || after.Paths[1] != "Наука" {
		t.Fatal("lost folder order after migration", after, err)
	}
	var folder string
	if err := db.QueryRow(ctx, "SELECT folder FROM feeds WHERE id=$1", feeds[0].ID).Scan(&folder); err != nil || folder != "Мир/Новости" {
		t.Fatal(folder, err)
	}
	open()
	if reads.Load() != 1 {
		t.Fatal("unexpected object reads", reads.Load())
	}
	// A new process has a cold cache and must see the same stored body.
	mux = routes(db, &Store{c: c, bucket: "articles"}, p)
	open()
	if reads.Load() != 2 {
		t.Fatal("object missing after restart")
	}
	t.Run("Reddit add and refresh", func(t *testing.T) { exerciseReddit(t, p, request) })
}

// Optional smoke test against an explicitly configured live instance.
func TestLiveBridge(t *testing.T) {
	if os.Getenv("HYPETRAIN_TEST_BRIDGE") == "" {
		t.Skip("set HYPETRAIN_TEST_BRIDGE to a running RSS-Bridge URL")
	}
	t.Setenv("RSSBRIDGE_URL", os.Getenv("HYPETRAIN_TEST_BRIDGE"))
	w := httptest.NewRecorder()
	bridgeCatalog(w, httptest.NewRequest("GET", "/api/bridges", nil))
	var list map[string]json.RawMessage
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list) == 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	t.Log("Catalog entries:", len(list))
	s := Source{Kind: "bridge", Bridge: "BleepingComputerBridge", Limit: 3}
	if err := s.validate(); err != nil {
		t.Fatal(err)
	}
	result, err := s.read(context.Background(), "")
	if err != nil || len(result.Items) == 0 {
		t.Fatal(err)
	}
	t.Log("Feed:", result.Title, "items:", len(result.Items))
}

func TestJSONList(t *testing.T) {
	base, _ := url.Parse("https://example.org/list")
	s := Source{Kind: "json", URL: base.String(), Row: "data.posts", Headline: "title", Link: "link.href", Summary: "description", Author: "authors.0.name", Date: "timestamp"}
	if err := s.validate(); err != nil {
		t.Fatal(err)
	}
	result, err := readJSONList([]byte(`{"data":{"posts":[{"title":"News","link":{"href":"/post"},"authors":[{"name":"User"}],"description":"<p>Text</p>","timestamp":1704067200000}]}}`), base, s)
	if err != nil || len(result.Items) != 1 {
		t.Fatal(result, err)
	}
	it := result.Items[0]
	if it.Author() != "User" || it.Text() != "Text" || it.URL != "https://example.org/post" || it.DatePublished != "2024-01-01T00:00:00Z" {
		t.Fatal(it)
	}
	if _, err = readJSONList([]byte(`[]`), base, s); err == nil {
		t.Fatal("missing array accepted")
	}
}

func TestBridgeFailureIsNotAPublication(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/atom+xml")
		io.WriteString(w, `<feed xmlns="http://www.w3.org/2005/Atom"><title>Reddit</title><entry><title>Bridge returned error 302! (20800)</title><id>error</id><content>HttpException Trace private-data</content></entry></feed>`)
	}))
	defer srv.Close()
	t.Setenv("RSSBRIDGE_URL", srv.URL)
	req := httptest.NewRequest("POST", "/api/feeds/preview", strings.NewReader(`{"kind":"bridge","bridge":"YoutubeBridge","params":{"s":"news"}}`))
	w := httptest.NewRecorder()
	previewSource(w, req, "")
	if w.Code != 422 || !strings.Contains(w.Body.String(), "HTTP 302") || strings.Contains(w.Body.String(), "private-data") {
		t.Fatalf("unexpected preview: %d %s", w.Code, w.Body)
	}
}

func TestHubCatalog(t *testing.T) {
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/namespace" {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, `{"github":{"name":"GitHub","url":"github.com","routes":{"/repos/:user":{"name":"Repos","example":"/github/repos/example","description":"unused"}}}}`)
	}))
	defer hub.Close()
	w := httptest.NewRecorder()
	hubCatalog(w, httptest.NewRequest("GET", "/api/hub-routes", nil), hub.URL+"/")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"/repos/:user":{"name":"Repos","example":"/github/repos/example"}`) || strings.Contains(w.Body.String(), "unused") {
		t.Fatalf("unexpected catalog: %d %s", w.Code, w.Body.String())
	}
}

func TestMarkdownSources(t *testing.T) {
	base, _ := url.Parse("https://example.org/feed")
	data := []byte(`{"version":"https://jsonfeed.org/version/1.1","title":"Test","items":[{"id":"a","content_text":"## Title\n\n<script>"},{"id":"b","content_html":"<p>Hi</p>","content_text":"Hi"}]}`)
	result, err := readSyndication(data, base)
	if err != nil || len(result.Items) != 2 || result.Items[0].ContentText != "## Title\n\n<script>" || result.Items[0].ContentHTML != "" || result.Items[1].ContentHTML != "<p>Hi</p>" {
		t.Fatal(result, err)
	}
	result, err = readJSONList([]byte(`[{"title":"Post","url":"/post","text":"## Title\n\n- one\n- two"}]`), base, Source{Headline: "title", Link: "url", Summary: "text"})
	if err != nil || result.Items[0].ContentText != "## Title\n\n- one\n- two" {
		t.Fatal(result, err)
	}
}

func TestSyndicationFullText(t *testing.T) {
	base, _ := url.Parse("https://example.org/feed")
	data := []byte(`<rss version="2.0" xmlns:rbc_news="https://www.rbc.ru" xmlns:press="https://example.org/press" xmlns:content="http://purl.org/rss/1.0/modules/content/">
	<channel><title>РБК</title>
	<item><guid>1</guid><description>Анонс</description><rbc_news:anons>Анонс</rbc_news:anons>
	<rbc_news:full-text><![CDATA[
Первый абзац.

Второй абзац.]]></rbc_news:full-text></item>
	<item><guid>2</guid><description>Описание</description><rbc_news:full-text>  </rbc_news:full-text></item>
	<item><guid>3</guid><content:encoded><![CDATA[<p>Статья</p>]]></content:encoded>
	<rbc_news:full-text>Текст</rbc_news:full-text></item>
	<item><guid>4</guid><description>Анонс</description>
	<press:full-text><![CDATA[<p>Материал</p>]]></press:full-text></item>
	<item><guid>5</guid><description>Анонс</description><full-text>Без префикса</full-text></item>
	<item><guid>6</guid><press:fullText>Другой регистр</press:fullText></item>
	<item><guid>7</guid><full_text>Подчёркивание</full_text></item>
	</channel></rss>`)
	result, err := readSyndication(data, base)
	if err != nil {
		t.Fatal(err)
	}
	want := []struct{ text, html string }{
		{text: "Первый абзац.\n\nВторой абзац."},
		{text: "Описание"},
		{html: "<p>Статья</p>"},
		{html: "<p>Материал</p>"},
		{text: "Без префикса"},
		{text: "Другой регистр"},
		{text: "Подчёркивание"},
	}
	if len(result.Items) != len(want) {
		t.Fatalf("got %d items, want %d", len(result.Items), len(want))
	}
	for i, item := range result.Items {
		if item.ContentHTML != want[i].html || item.ContentText != want[i].text {
			t.Errorf("item %d: HTML %q, text %q, want %+v", i+1, item.ContentHTML, item.ContentText, want[i])
		}
	}
}

func TestFeedPageFetch(t *testing.T) {
	base, _ := url.Parse("https://example.org/feed")
	data := []byte(`<rss version="2.0" xmlns:rbc_news="https://www.rbc.ru" xmlns:press="https://example.org/press">
	<channel><title>News</title>
	<item><guid>1</guid><press:full-text>Статья</press:full-text></item>
	<item><guid>2</guid><description>Фото</description><rbc_news:type>photoslider</rbc_news:type></item>
	<item><guid>3</guid><description>Анонс</description></item>
	</channel></rss>`)
	result, err := readSyndication(data, base)
	if err != nil || len(result.Items) != 3 {
		t.Fatal(result, err)
	}
	// Without a URL, any attempt to fetch a page returns an error.
	s := Source{Full: true}
	for i, it := range result.Items {
		if err := s.enrich(t.Context(), &it); (err != nil) != (i == 2) {
			t.Errorf("item %d: unexpected enrichment result: %v", i+1, err)
		}
	}
	s.Body = ".custom"
	if err := s.enrich(t.Context(), &result.Items[0]); err == nil {
		t.Fatal("explicit selector should still request the page")
	}
}

func TestArticleSelectorErrors(t *testing.T) {
	server := mockSourceServer(t)
	for _, tc := range []struct{ selector, remove, want string }{
		{".article__text", "", "нет блока"},
		{".body", "p", "нет текста"},
	} {
		s := Source{Full: true, Body: tc.selector, Remove: tc.remove}
		it := Item{URL: server.URL + "/1", ContentText: "Статья из RSS", skipPageFetch: true}
		err := s.enrich(t.Context(), &it)
		if err == nil || !strings.Contains(err.Error(), tc.selector) || !strings.Contains(err.Error(), tc.want) || it.Text() != "Статья из RSS" {
			t.Fatal(it, err)
		}
	}
}
