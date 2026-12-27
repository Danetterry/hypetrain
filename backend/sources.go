package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/PuerkitoBio/goquery"
	"github.com/andybalholm/cascadia"
	"github.com/mmcdole/gofeed"
	"github.com/mmcdole/gofeed/atom"
	jsonfeed "github.com/mmcdole/gofeed/json"
	"golang.org/x/net/html/charset"
)

// Source is persisted separately from the human-readable route. Old rows with
// no source retain the original RSSHub JSON handling.
type Source struct {
	Proxy     string            `json:"proxy,omitempty"`
	Kind      string            `json:"kind"`
	URL       string            `json:"url"`
	Name      string            `json:"name"`
	Bridge    string            `json:"bridge"`
	Params    map[string]string `json:"params"`
	Row       string            `json:"row"`
	Headline  string            `json:"headline"`
	Link      string            `json:"link"`
	Attribute string            `json:"attribute"`
	Summary   string            `json:"summary"`
	Author    string            `json:"author"`
	Date      string            `json:"date"`
	Remove    string            `json:"remove"`
	Full      bool              `json:"full"`
	Body      string            `json:"body"`
	Include   string            `json:"include"`
	Exclude   string            `json:"exclude"`
	Limit     int               `json:"limit"`
}

type sourceResult struct {
	icons   feedIcons
	Title   string      `json:"title"`
	Items   []Item      `json:"items"`
	Choices []Candidate `json:"choices,omitempty"`
	Warning string      `json:"warning,omitempty"`
}

// RSS-Bridge may report an upstream failure as an Atom entry with HTTP 200.
var bridgeFailure = regexp.MustCompile(`^Bridge returned error ([0-9]+)!(?: \([0-9]+\))?$`)
var bridgeID = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

func bridgeBase() string {
	return strings.TrimRight(cmp.Or(os.Getenv("RSSBRIDGE_URL"), "http://rss-bridge"), "/")
}

func publicIP(ip net.IP) bool {
	return ip.IsGlobalUnicast() && !ip.IsPrivate() && !carrierNet.Contains(ip) && !specialNet.Contains(ip) && !nat64Net.Contains(ip)
}

var _, carrierNet, _ = net.ParseCIDR("100.64.0.0/10")
var _, specialNet, _ = net.ParseCIDR("192.0.0.0/24")
var _, nat64Net, _ = net.ParseCIDR("64:ff9b::/96")

// Check the actual destination on every dial, including redirects and DNS changes.
var publicClient = &http.Client{Timeout: 12 * time.Second, Transport: &http.Transport{
	MaxIdleConns: 12, IdleConnTimeout: 30 * time.Second,
	DialContext: (&net.Dialer{Timeout: 6 * time.Second, ControlContext: checkDestination}).DialContext,
}, CheckRedirect: func(req *http.Request, via []*http.Request) error {
	if len(via) >= 6 || !webURL(req.URL) {
		return errors.New("недопустимое перенаправление")
	}
	return nil
}}

func checkDestination(_ context.Context, network, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil || !publicIP(net.ParseIP(host)) {
		return errors.New("нужен публичный адрес сайта")
	}
	return nil
}
func webURL(u *url.URL) bool {
	return u != nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil
}
func absolute(base *url.URL, ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.HasPrefix(ref, "#") {
		return ""
	}
	u, err := base.Parse(ref)
	if err != nil || !webURL(u) {
		return ""
	}
	return u.String()
}

func (s *Source) validate() error {
	if (s.Kind == "bridge" || s.Kind == "hub") && !slices.Contains(adapterModes, s.Proxy) {
		return errors.New("выберите режим подключения адаптера")
	}
	if _, err := currentProxy().route(s.Proxy); err != nil {
		return err
	}
	s.URL = strings.TrimSpace(s.URL)
	s.Name = strings.TrimSpace(s.Name)
	if s.Limit == 0 {
		s.Limit = 30
	}
	if s.Limit < 1 || s.Limit > 200 || len([]rune(s.Name)) > 200 || len(s.URL) > 2000 {
		return errors.New("проверьте длину адреса, названия и лимит (1–200)")
	}
	switch s.Kind {
	case "auto", "feed", "html", "json":
		u, err := url.Parse(s.URL)
		if err != nil || !webURL(u) {
			return errors.New("укажите адрес с https:// или http://")
		}
		if s.Kind == "json" && (s.Headline == "" || s.Link == "") {
			return errors.New("укажите поля заголовка и ссылки")
		}
		if s.Kind == "html" && strings.TrimSpace(s.Row) == "" {
			return errors.New("задайте CSS-селектор публикации")
		}
	case "reddit":
		sub := strings.TrimPrefix(strings.Trim(s.URL, "/"), "r/")
		if !subredditName.MatchString(sub) {
			return errors.New("укажите имя сабреддита, например r/LocalLLaMA")
		}
		if s.Proxy != "direct" {
			return errors.New("для Reddit API явно выберите «Напрямую»")
		}
		if s.Full {
			return errors.New("Reddit API уже возвращает текст поста; отключите загрузку страницы")
		}
		s.URL = sub
		if _, err := redditCredentials(); err != nil {
			return err
		}
	case "hub":
		if !strings.HasPrefix(s.URL, "/") || strings.HasPrefix(s.URL, "//") {
			return errors.New("маршрут RSSHub начинается с /")
		}
		u, err := url.ParseRequestURI(s.URL)
		if err != nil || u.IsAbs() {
			return errors.New("проверьте маршрут RSSHub")
		}
	case "bridge":
		if !bridgeID.MatchString(s.Bridge) {
			return errors.New("выберите адаптер RSS-Bridge")
		}
		for key := range s.Params {
			if !bridgeID.MatchString(strings.ReplaceAll(key, "/", "_")) {
				return errors.New("недопустимый параметр RSS-Bridge")
			}
		}
	default:
		return errors.New("неизвестный способ добавления")
	}
	selectors := []string{s.Remove, s.Body}
	if s.Kind == "html" {
		selectors = append(selectors, s.Row, s.Headline, s.Link, s.Summary, s.Author, s.Date)
	}
	for _, sel := range selectors {
		if sel != "" {
			if _, err := cascadia.ParseGroup(sel); err != nil || len(sel) > 512 {
				return fmt.Errorf("проверьте CSS-селектор %q", sel)
			}
		}
	}
	return nil
}
func (s Source) route() string {
	switch s.Kind {
	case "reddit":
		return "Reddit API/r/" + strings.ToLower(s.URL)
	case "bridge":
		return "RSS-Bridge/" + s.Bridge + "?" + s.parameters().Encode()
	case "html", "json":
		hash := sha256.Sum256([]byte(s.Row))
		return fmt.Sprintf("%s#%s-%x", s.URL, s.Kind, hash[:6])
	}
	return s.URL
}
func (s Source) parameters() url.Values {
	q := url.Values{}
	for k, v := range s.Params {
		if v != "" {
			q.Set(k, v)
		}
	}
	if sub := s.redditSubreddit(); sub != "" {
		q.Set("r", sub)
	}
	if s.Bridge == "RedditBridge" && q.Get("d") == "Hot" {
		// The bridge catalog uses the display label as the default.
		q.Set("d", "hot")
	}
	q.Set("action", "display")
	q.Set("bridge", s.Bridge)
	q.Set("format", "Atom")
	return q
}
func (s Source) endpoint(hub string) (string, *http.Client, error) {
	c, err := sourceClient(s.Proxy)
	if err != nil {
		return "", nil, err
	}
	switch s.Kind {
	case "bridge":
		return s.adapterBase(bridgeBase()) + "/?" + s.parameters().Encode(), client, nil
	case "hub":
		u, _ := url.Parse(s.URL)
		q := u.Query()
		q.Set("format", "json")
		u.RawQuery = q.Encode()
		return strings.TrimRight(s.adapterBase(hub), "/") + u.String(), client, nil
	}
	return s.URL, c, nil
}

// Keep the upstream error body out of the UI. Some APIs use 422 for both
// invalid input and transient server-side timeouts.
type sourceHTTPError struct {
	status     int
	detail     []byte
	retryAfter string
	reset      string
}

func (e *sourceHTTPError) Error() string {
	return fmt.Sprintf("источник ответил HTTP %d", e.status)
}

func downloadSource(ctx context.Context, c *http.Client, address string) ([]byte, *url.URL, string, error) {
	const maxSize = 6 << 20
	data, base, mime, err := downloadLimited(ctx, c, address, maxSize+1)
	if len(data) > maxSize {
		return nil, nil, "", errors.New("ответ источника больше 6 МБ")
	}
	return data, base, mime, err
}

func downloadLimited(ctx context.Context, c *http.Client, address string, limit int64) ([]byte, *url.URL, string, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", address, nil)
	if err != nil {
		return nil, nil, "", err
	}
	req.Header.Set("User-Agent", "Hypetrain/1.0 (Feed reader)")
	resp, err := c.Do(req)
	if err != nil {
		return nil, nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		failure := &sourceHTTPError{status: resp.StatusCode, retryAfter: resp.Header.Get("Retry-After"), reset: resp.Header.Get("X-RateLimit-Reset")}
		if resp.StatusCode == http.StatusUnprocessableEntity || resp.StatusCode == http.StatusServiceUnavailable {
			failure.detail, _ = io.ReadAll(io.LimitReader(resp.Body, 4096))
		}
		return nil, nil, "", failure
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	return data, resp.Request.URL, resp.Header.Get("Content-Type"), err
}
func pageDoc(data []byte, mime string) (*goquery.Document, error) {
	reader, err := charset.NewReader(bytes.NewReader(data), mime)
	if err != nil {
		return nil, err
	}
	return goquery.NewDocumentFromReader(reader)
}
func setAuthor(it *Item, name string) {
	if name != "" {
		it.Authors = append(it.Authors, struct {
			Name string `json:"name"`
		}{name})
	}
}

// gofeed prefers the wide Atom logo and discards the small icon when both exist.
type atomTranslator struct {
	gofeed.DefaultAtomTranslator
	icon string
}

func (t *atomTranslator) Translate(raw any) (*gofeed.Feed, error) {
	feed, err := t.DefaultAtomTranslator.Translate(raw)
	if err == nil {
		t.icon = raw.(*atom.Feed).Icon
	}
	return feed, err
}

// gofeed folds content_text and content_html into Content. Retain the
// original distinction so Markdown (including code with tags) stays text.
type jsonTranslator struct {
	gofeed.DefaultJSONTranslator
	textOnly []bool
	favicon  string
}

func (t *jsonTranslator) Translate(raw any) (*gofeed.Feed, error) {
	feed, err := t.DefaultJSONTranslator.Translate(raw)
	if err == nil {
		t.favicon = raw.(*jsonfeed.Feed).Favicon
		for _, item := range raw.(*jsonfeed.Feed).Items {
			t.textOnly = append(t.textOnly, item.ContentHTML == "")
		}
	}
	return feed, err
}

func syndicationContent(entry *gofeed.Item) (content string, skipPageFetch bool) {
	if strings.TrimSpace(entry.Content) != "" {
		return entry.Content, false
	}
	// Publishers use different namespaces for full text. Keep the choice
	// stable when several extensions provide the same field.
	namespaces := slices.Sorted(maps.Keys(entry.Extensions))
	for _, name := range []string{"full-text", "fulltext", "full_text", "fullText"} {
		if text := strings.TrimSpace(entry.Custom[name]); text != "" {
			return text, true
		}
		for _, ns := range namespaces {
			for _, field := range entry.Extensions[ns][name] {
				if text := strings.TrimSpace(field.Value); text != "" {
					return text, true
				}
			}
		}
	}
	// Photo galleries can have only a title and no article body.
	for _, fields := range entry.Extensions {
		for _, field := range fields["type"] {
			if strings.TrimSpace(field.Value) == "photoslider" {
				return entry.Description, true
			}
		}
	}
	return entry.Description, false
}

func readSyndication(data []byte, base *url.URL) (sourceResult, error) {
	var result sourceResult
	parser := gofeed.NewParser()
	translator := &jsonTranslator{}
	parser.JSONTranslator = translator
	atom := &atomTranslator{}
	parser.AtomTranslator = atom
	f, err := parser.Parse(bytes.NewReader(data))
	if err != nil {
		return result, err
	}
	result.Title = f.Title
	result.icons.Home = absolute(base, f.Link)
	result.icons.Favicon = absolute(base, cmp.Or(translator.favicon, atom.icon))
	if f.Image != nil {
		result.icons.Icon = absolute(base, f.Image.URL)
	}
	for i, entry := range f.Items {
		it := Item{URL: absolute(base, entry.Link), Title: stripHTML(entry.Title)}
		it.ContentHTML, it.skipPageFetch = syndicationContent(entry)
		if (f.FeedType == "json" && translator.textOnly[i]) || (f.FeedType != "json" && !tagRe.MatchString(it.ContentHTML)) {
			it.ContentText, it.ContentHTML = it.ContentHTML, ""
		}
		it.ID = cmp.Or(it.URL, entry.GUID)
		if it.ID == "" {
			continue
		}
		if it.URL == "" {
			it.ID = base.String() + "#" + it.ID
		}
		if len(entry.Authors) > 0 && entry.Authors[0] != nil {
			setAuthor(&it, entry.Authors[0].Name)
		} else if entry.Author != nil {
			setAuthor(&it, entry.Author.Name)
		}
		if t := cmp.Or(entry.PublishedParsed, entry.UpdatedParsed); t != nil {
			it.DatePublished = t.Format(time.RFC3339)
		}
		result.Items = append(result.Items, it)
	}
	return result, nil
}
func textOf(node *goquery.Selection) string { return strings.Join(strings.Fields(node.Text()), " ") }
func part(row *goquery.Selection, sel string) *goquery.Selection {
	if row.Is(sel) {
		return row
	}
	return row.Find(sel).First()
}
func readPage(doc *goquery.Document, base *url.URL, s Source) sourceResult {
	result := sourceResult{Title: textOf(doc.Find("title").First())}
	base = pageBase(doc, base)
	result.icons = pageIcons(doc, base)
	if s.Kind == "auto" {
		doc.Find("link[rel~=alternate][href], a[href]").EachWithBreak(func(_ int, n *goquery.Selection) bool {
			ref := absolute(base, n.AttrOr("href", ""))
			mime := n.AttrOr("type", "")
			if ref != "" && (strings.Contains(mime, "rss") || strings.Contains(mime, "atom") || strings.Contains(mime, "feed+json") || strings.HasSuffix(strings.TrimRight(ref, "/"), "/feed") || strings.HasSuffix(ref, "/rss") || strings.HasSuffix(ref, "/rss.xml") || strings.HasSuffix(ref, "/feed.xml") || strings.HasSuffix(ref, ".rss") || strings.HasSuffix(ref, ".atom")) {
				for _, c := range result.Choices {
					if c.Route == ref {
						return true
					}
				}
				result.Choices = append(result.Choices, Candidate{base.Host, cmp.Or(n.AttrOr("title", ""), textOf(n), mime, "Лента"), ref})
			}
			return len(result.Choices) < 12
		})
	}
	doc.Find("script,style,noscript,template").Remove()
	if s.Remove != "" {
		doc.Find(s.Remove).Remove()
	}
	if s.Row == "" {
		doc.Find("nav,footer,[role=navigation],form").Remove()
		for _, sel := range []string{"article", ".post, .news-item, .entry", "main li:has(a[href])", "h2:has(a), h3:has(a)", "main a[href]", "a[href]"} {
			if doc.Find(sel).Length() > 0 {
				s.Row = sel
				break
			}
		}
	}
	doc.Find(s.Row).EachWithBreak(func(_ int, row *goquery.Selection) bool {
		headline := part(row, cmp.Or(s.Headline, "h1,h2,h3,h4,.title"))
		link := part(row, cmp.Or(s.Link, "a[href]"))
		if s.Link == "" && headline.Length() > 0 {
			if a := part(headline, "a[href]"); a.Length() > 0 {
				link = a
			} else if a = headline.Closest("a[href]"); a.Length() > 0 {
				link = a
			}
		}
		ref := absolute(base, link.AttrOr(cmp.Or(s.Attribute, "href"), ""))
		if ref == "" {
			return true
		}
		it := Item{URL: ref, ID: ref, Title: cmp.Or(textOf(headline), textOf(link), link.AttrOr("title", "")), ContentText: textOf(part(row, cmp.Or(s.Summary, ".summary,.excerpt,p")))}
		if it.Title == "" {
			return true
		}
		setAuthor(&it, textOf(part(row, cmp.Or(s.Author, "[rel=author],.author"))))
		d := part(row, cmp.Or(s.Date, "time"))
		it.DatePublished = sourceDate(d.AttrOr("datetime", textOf(d)))
		result.Items = append(result.Items, it)
		return len(result.Items) < 2000
	})
	return result
}

func matchesWords(words, text string) bool {
	for _, word := range strings.Split(strings.ToLower(words), ",") {
		if w := strings.TrimSpace(word); w != "" && strings.Contains(text, w) {
			return true
		}
	}
	return false
}

// RSS-Bridge can return an error entry in Atom with HTTP 200. Decode it
// inside the same retry budget used for actual gateway errors.
func readBridge(data []byte, base *url.URL) (sourceResult, error) {
	result, err := readSyndication(data, base)
	if err != nil {
		return sourceResult{}, problem("parse", "RSS-Bridge не вернул RSS, Atom или JSON Feed", err)
	}
	for _, it := range result.Items {
		if m := bridgeFailure.FindStringSubmatch(strings.TrimSpace(it.Title)); m != nil {
			switch m[1] {
			case "401", "403", "429", "502", "503", "504":
				status, _ := strconv.Atoi(m[1])
				return sourceResult{}, &sourceHTTPError{status: status}
			case "302":
				return sourceResult{}, &sourceProblem{category: "http", status: 302, message: "RSS-Bridge: сайт перенаправил запрос (HTTP 302). Адаптер не получил публикации. Проверьте параметры источника."}
			}
			status, _ := strconv.Atoi(m[1])
			return sourceResult{}, &sourceProblem{category: "http", status: status, message: "RSS-Bridge не получил публикации. Проверьте параметры адаптера и доступ к сайту."}
		}
	}

	result.Title = cmp.Or(result.Title, base.Hostname())
	return result, nil
}

func (s Source) readPrimary(ctx context.Context, hub string) (sourceResult, error) {
	if s.Kind == "reddit" {
		return s.redditOfficial(ctx)
	}
	address, c, err := s.endpoint(hub)
	if err != nil {
		return sourceResult{}, err
	}
	payload, err := s.fetchFeed(ctx, c, address)
	if err != nil {
		return sourceResult{}, err
	}
	if s.Kind == "bridge" {
		return payload.bridge, nil
	}
	data, base, mime := payload.data, payload.base, payload.mime
	var result sourceResult
	if s.Kind == "json" {
		result, err = readJSONList(data, base, s)
		if err != nil {
			return result, problem("parse", "Не удалось разобрать JSON API. Проверьте пути к полям.", err)
		}
	} else if s.Kind != "html" {
		result, err = readSyndication(data, base)
	}
	if s.Kind == "auto" && err != nil && strings.Contains(mime, "json") {
		return result, problem("parse", "Это не JSON Feed. Выберите JSON API и укажите путь к списку публикаций.", err)
	}
	if s.Kind == "html" || err != nil && s.Kind == "auto" {
		doc, e := pageDoc(data, mime)
		if e != nil {
			return result, problem("parse", "Не удалось разобрать HTML-страницу.", e)
		}
		result = readPage(doc, base, s)
	} else if err != nil {
		return result, problem("parse", "Ответ не похож на RSS, Atom или JSON Feed. Проверьте адрес или выберите HTML.", err)
	}
	if s.Kind != "hub" && result.icons.Home == "" {
		result.icons.Home = absolute(base, "/")
	}
	result.Title = cmp.Or(result.Title, base.Hostname())
	return result, nil
}

func (s Source) read(ctx context.Context, hub string) (sourceResult, error) {
	reddit := s.Kind == "bridge" && s.Bridge == "RedditBridge"
	if reddit {
		if until := time.Unix(0, bridgeResume.Load()); time.Now().Before(until) {
			return sourceResult{}, problem("rate_limit", fmt.Sprintf("Запросы к RedditBridge приостановлены до %s", until.UTC().Format(time.RFC3339)), nil)
		}
	}
	sub := s.redditSubreddit()
	primaryCtx := ctx
	if sub != "" {
		// The 23-second preview reserves ~11s for the archive. Background
		// refresh can use RSS-Bridge's full 20-second HTTP request budget.
		budget := 20 * time.Second
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < 30*time.Second {
			budget = 12 * time.Second
		}
		var cancel context.CancelFunc
		primaryCtx, cancel = context.WithTimeout(ctx, budget)
		defer cancel()
	}
	result, err := s.readPrimary(primaryCtx, hub)
	var failure *sourceHTTPError
	if reddit && errors.As(err, &failure) && failure.stopReddit() {
		failure.pauseReddit(&bridgeResume, time.Now())
		return sourceResult{}, err
	}
	if sub != "" && ctx.Err() == nil && (err != nil || len(result.Items) == 0) {
		primaryErr := err
		result, err = s.redditArchive(ctx, sub)
		if primaryErr != nil && err != nil {
			return sourceResult{}, fmt.Errorf("%v. %w", primaryErr, err)
		}
	}
	if err != nil {
		return sourceResult{}, err
	}
	result.Title = truncate(cmp.Or(s.Name, result.Title), 200)
	seen := map[string]bool{}
	items := result.Items
	result.Items = nil
	for _, it := range items {
		if seen[it.ID] {
			continue
		}
		text := strings.ToLower(it.Title + " " + it.Text())
		if s.Include != "" && !matchesWords(s.Include, text) || matchesWords(s.Exclude, text) {
			continue
		}
		seen[it.ID] = true
		if it.Text() == "" {
			it.ContentText = it.Title
		}
		if it.Text() == "" {
			continue
		}
		it.Title = truncate(cmp.Or(it.Title, truncate(it.Text(), 90)), 500)
		result.Items = append(result.Items, it)
		if len(result.Items) == s.Limit {
			break
		}
	}
	if len(result.Items) == 0 && len(result.Choices) == 0 {
		return result, problem("empty", "Публикации не найдены. Проверьте фильтры, селекторы или выберите другой способ.", nil)
	}
	return result, nil
}

func (s Source) enrich(ctx context.Context, it *Item) error {
	if !s.Full || (it.skipPageFetch && s.Body == "") {
		return nil
	}
	if it.URL == "" {
		return errors.New("нет адреса статьи")
	}
	c, err := sourceClient(s.Proxy)
	if err != nil {
		return err
	}
	data, _, mime, err := downloadSource(ctx, c, it.URL)
	if err != nil {
		return err
	}
	doc, err := pageDoc(data, mime)
	if err != nil {
		return err
	}
	doc.Find("script,style,noscript,nav,footer,aside,form,template").Remove()
	if s.Remove != "" {
		doc.Find(s.Remove).Remove()
	}
	var body *goquery.Selection
	for _, sel := range []string{s.Body, "[itemprop=articleBody]", "article", "main", "body"} {
		if sel != "" {
			body = doc.Find(sel).First()
			if body.Length() > 0 || s.Body != "" {
				break
			}
		}
	}
	if s.Body != "" && body.Length() == 0 {
		return fmt.Errorf("на странице нет блока по селектору «%s». Проверьте селектор полного текста и правила удаления", s.Body)
	}
	var parts []string
	body.Find("p,h2,h3,h4,li,blockquote,pre").Each(func(_ int, n *goquery.Selection) {
		if n.Find("p,li").Length() == 0 && textOf(n) != "" {
			parts = append(parts, textOf(n))
		}
	})
	text := cmp.Or(strings.Join(parts, "\n\n"), textOf(body))
	if text == "" {
		if s.Body != "" {
			return fmt.Errorf("блок по селектору «%s» найден, но в нём нет текста", s.Body)
		}
		return errors.New("не удалось автоматически найти текст статьи на странице")
	}
	it.ContentText = text
	it.ContentHTML = ""
	return nil
}
