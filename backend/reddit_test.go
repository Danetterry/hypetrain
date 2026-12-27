package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

type archiveTransport func(*http.Request) (*http.Response, error)

func (f archiveTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRedditFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `<feed xmlns="http://www.w3.org/2005/Atom"><title>Reddit</title><entry><title>Bridge returned error 302! (20800)</title><id>error</id></entry></feed>`)
	}))
	defer srv.Close()
	t.Setenv("RSSBRIDGE_URL", srv.URL)
	s := Source{Kind: "bridge", Bridge: "RedditBridge", Params: map[string]string{"r": "localllama", "d": "hot", "t": "week", "min_comments": "-1"}, Limit: 30}
	if os.Getenv("HYPETRAIN_TEST_REDDIT") == "1" {
		live := s
		live.Params = map[string]string{"r": "LocalLLaMA", "t": "week"}
		ctx, cancel := context.WithTimeout(t.Context(), 23*time.Second)
		defer cancel()
		res, err := live.read(ctx, "")
		if err != nil || len(res.Items) == 0 || !strings.Contains(res.Warning, "Arctic Shift") {
			t.Fatal(err)
		}
		t.Log(len(res.Items), res.Items[0].URL, res.Items[0].DatePublished)
	}
	old := publicClient
	defer func() { publicClient = old }()
	s.Params["t"] = "all"
	s.Params["search"] = "private"
	s.Params["score"] = "2"
	publicClient = &http.Client{Transport: archiveTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "arctic-shift.photon-reddit.com" || r.URL.Query().Get("subreddit") != "localllama" || strings.Contains(r.URL.String(), "private") {
			t.Fatal(r.URL)
		}
		body := `{"data":[{"id":"abc","subreddit":"LocalLLaMA","title":"Private models","score":3,"created_utc":1700000000,"author":"Ada","selftext":"Test"},{"id":"def","subreddit":"LocalLLaMA","title":"Private","score":1},{"id":"xyz","subreddit":"LocalLLaMA","title":"Public","score":3}]}`
		return &http.Response{StatusCode: 200, Request: r, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	res, err := s.read(t.Context(), "")
	if err != nil || len(res.Items) != 1 || res.Items[0].URL != "https://www.reddit.com/r/LocalLLaMA/comments/abc/" || res.Items[0].Author() != "Ada" || res.Warning == "" {
		t.Fatalf("fallback: %+v %v", res, err)
	}
}

func TestArchiveTimeoutRetry(t *testing.T) {
	old := publicClient
	defer func() { publicClient = old }()
	calls := 0
	publicClient = &http.Client{Transport: archiveTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		status, body := 422, `{"data":null,"error":"Timeout. Maybe slow down a bit"}`
		switch calls {
		case 1:
			if r.URL.RawQuery != "subreddit=localllama&limit=30&sort=desc" {
				t.Fatal(r.URL)
			}
		case 2, 3:
			if r.URL.RawQuery != "subreddit=localllama&after=7d&limit="+map[int]string{2: "15", 3: "5"}[calls]+"&sort=desc" {
				t.Fatal(r.URL)
			}
			if calls == 2 {
				break
			}
			status, body = 200, `{"data":[{"id":"abc","subreddit":"LocalLLaMA","title":"Recovered","created_utc":1700000000}]}`
		default:
			body = `{"error":"Invalid field"}`
		}
		return &http.Response{StatusCode: status, Request: r, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	s := Source{Params: map[string]string{"r": "localllama"}, Limit: 30}
	result, err := s.redditArchive(t.Context(), "localllama")
	if err != nil || calls != 3 || len(result.Items) != 1 || result.Items[0].Title != "Recovered" {
		t.Fatalf("%d calls: %v %+v", calls, err, result)
	}
	_, err = s.redditArchive(t.Context(), "localllama")
	if calls != 4 || err == nil || strings.Contains(err.Error(), "Invalid field") {
		t.Fatalf("permanent error: %d calls: %v", calls, err)
	}
}

func TestArchiveRedirectRecovery(t *testing.T) {
	old := publicClient
	defer func() { publicClient = old }()
	calls := 0
	publicClient = &http.Client{Transport: archiveTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		resp := &http.Response{Request: r, Header: http.Header{}, Body: http.NoBody}
		switch calls {
		case 1:
			deadline, ok := r.Context().Deadline()
			if !ok || time.Until(deadline) < 8*time.Second {
				t.Fatal("short proxy timeout")
			}
			resp.StatusCode = 301
			resp.Header.Set("Location", r.URL.String())
		case 2:
			if r.URL.RawQuery != "subreddit=LocalLLaMA&after=7d&limit=15&sort=desc" {
				t.Fatal(r.URL)
			}
			resp.StatusCode = 500
		case 3:
			if r.URL.Query().Get("after") != "7d" {
				t.Fatal(r.URL)
			}
			resp.StatusCode = 200
			resp.Body = io.NopCloser(strings.NewReader(`{"data":[{"id":"abc","subreddit":"LocalLLaMA","title":"Recovered"}]}`))
		default:
			t.Fatal(r.URL)
		}
		return resp, nil
	})}
	ctx, cancel := context.WithTimeout(t.Context(), 16*time.Second)
	defer cancel()
	res, err := (Source{Proxy: "direct"}).redditArchive(ctx, "LocalLLaMA")
	if err != nil || len(res.Items) != 1 || calls != 3 {
		t.Fatalf("%d calls: %v %+v", calls, err, res)
	}
}

const redditFixture = `{"kind":"bridge","bridge":"RedditBridge","params":{"r":"r/LocalLLaMA","d":"Hot","t":"week"},"proxy":"direct","limit":30}`

func mockReddit(t *testing.T, status int, body string, archive archiveTransport) {
	t.Helper()
	mockAdapter(t, func(r *http.Request) (*http.Response, error) {
		q := r.URL.Query()
		if r.URL.Host != "rss-bridge-direct" || q.Get("r") != "LocalLLaMA" || q.Get("d") != "hot" || q.Get("format") != "Atom" {
			t.Errorf("wrong bridge: %s", r.URL)
		}
		return fixtureResponse(r, status, body), nil
	})
	old := publicClient
	t.Cleanup(func() { publicClient = old })
	publicClient = &http.Client{Transport: archive}
}

func redditPreview() *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	previewSource(w, httptest.NewRequest("POST", "/api/feeds/preview", strings.NewReader(redditFixture)), "")
	return w
}

func TestRedditDenied(t *testing.T) {
	for _, code := range []int{401, 403, 429} {
		for _, embedded := range []bool{false, true} {
			t.Run(fmt.Sprint(code, embedded), func(t *testing.T) {
				defer bridgeResume.Store(0)
				status, body := code, ""
				if embedded {
					status = 200
					body = fmt.Sprintf(`<feed xmlns="http://www.w3.org/2005/Atom"><title>Reddit</title><entry><title>Bridge returned error %d! (20800)</title><id>error</id></entry></feed>`, code)
				}
				mockReddit(t, status, body, func(r *http.Request) (*http.Response, error) { t.Fatal("unexpected archive request"); return nil, nil })
				w := redditPreview()
				if w.Code != 422 || !strings.Contains(w.Body.String(), fmt.Sprint(code)) {
					t.Fatal(w.Code, w.Body)
				}
			})
		}
	}
}

func TestRedditSmallerRetry(t *testing.T) {
	calls := 0
	mockReddit(t, 500, "", func(r *http.Request) (*http.Response, error) {
		calls++
		q := r.URL.Query()
		if r.URL.Host != "arctic-shift.photon-reddit.com" || r.URL.Path != "/api/posts/search" || q.Get("subreddit") != "LocalLLaMA" || q.Get("sort") != "desc" {
			t.Fatal(r.URL)
		}
		if calls == 1 {
			return fixtureResponse(r, 500, ""), nil
		}
		if calls != 2 || q.Get("limit") != "15" || q.Get("after") != "7d" {
			t.Fatal(r.URL)
		}
		return fixtureResponse(r, 200, fmt.Sprintf(`{"data":[{"id":"abc","title":"Recovered","subreddit":"LocalLLaMA","created_utc":%d}]}`, time.Now().Unix())), nil
	})
	w := redditPreview()
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Recovered") || !strings.Contains(w.Body.String(), "Arctic Shift") {
		t.Fatal(w.Code, w.Body)
	}
}

func TestArchiveStops(t *testing.T) {
	for _, code := range []int{200, 401, 403, 429, 500} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			defer archiveResume.Store(0)
			calls := 0
			mockReddit(t, 500, "", func(r *http.Request) (*http.Response, error) {
				calls++
				res := fixtureResponse(r, code, `{"data":[]}`)
				if code == 500 {
					res.Header.Set("Retry-After", "120")
				}
				if code == 429 {
					res.Header.Set("X-RateLimit-Reset", "120")
				}
				return res, nil
			})
			if w := redditPreview(); w.Code != 422 {
				t.Fatal(w.Code, w.Body)
			}
			if code == 429 || code == 500 {
				if w := redditPreview(); w.Code != 422 || !strings.Contains(w.Body.String(), "приостановлены") {
					t.Fatal(w.Code, w.Body)
				}
			}
			if calls != 1 {
				t.Fatal(calls)
			}
		})
	}
	if !archiveTimeout(&sourceHTTPError{status: 422, detail: []byte(`{"error":"Query timed out"}`)}) {
		t.Fatal("unrecognized timeout")
	}
}

func exerciseReddit(t *testing.T, p *Pipeline, request func(string, string, string, int) string) {
	const outage = "RedditBridge недоступен, резервный источник Arctic Shift: источник ответил HTTP 500"
	mockAdapter(t, func(r *http.Request) (*http.Response, error) { return fixtureResponse(r, 500, ""), nil })
	old := publicClient
	defer func() { publicClient = old }()
	status, calls := 500, 0
	publicClient = &http.Client{Transport: archiveTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "arctic-shift.photon-reddit.com" {
			return fixtureResponse(r, 404, ""), nil
		}
		calls++
		body := fmt.Sprintf(`{"data":[{"id":"post1","title":"Saved post","selftext":"Полный текст","subreddit":"LocalLLaMA","created_utc":%d}]}`, time.Now().Unix())
		return fixtureResponse(r, status, body), nil
	})}
	if msg := request("POST", "/preview", redditFixture, 422); !strings.Contains(msg, outage) || calls != 3 {
		t.Fatal(msg, calls)
	}
	status = 200
	if msg := request("POST", "/preview", redditFixture, 200); !strings.Contains(msg, "Saved post") {
		t.Fatal(msg)
	}
	request("POST", "", `{"source":`+redditFixture+`}`, 204)
	savedEntry := feedJournal.snapshot()[0]
	if savedEntry.Operation != "add" || savedEntry.Outcome != "ok" || savedEntry.FeedID == 0 {
		t.Fatal(savedEntry)
	}
	ctx := t.Context()
	if p.fetchAll(ctx, Config{}) != 1 {
		t.Fatal("missing post")
	}
	var foundRefresh bool
	for _, entry := range feedJournal.snapshot() {
		if entry.Operation == "refresh" && entry.FeedID == savedEntry.FeedID && entry.Outcome == "ok" {
			foundRefresh = true
			break
		}
	}
	if !foundRefresh {
		t.Fatal("missing refresh journal")
	}

	check := func(failed bool) int64 {
		t.Helper()
		var id int64
		var msg string
		err := p.db.QueryRow(ctx, "SELECT a.id,f.last_error FROM feeds f JOIN articles a ON a.feed_id=f.id WHERE a.title='Saved post'").Scan(&id, &msg)
		if err != nil || failed && !strings.Contains(msg, outage) || !failed && msg != "" {
			t.Fatal(id, msg, err)
		}
		return id
	}
	id := check(false)
	status, calls = 500, 0
	if p.fetchAll(ctx, Config{}) != 0 || calls != 3 || check(true) != id {
		t.Fatal("failed refresh", calls)
	}
	status = 200
	if p.fetchAll(ctx, Config{}) != 0 || check(false) != id {
		t.Fatal("recovery changed stored post")
	}
}

func TestRedditBridgeRetryAfter(t *testing.T) {
	defer bridgeResume.Store(0)
	calls := 0
	mockAdapter(t, func(r *http.Request) (*http.Response, error) {
		calls++
		resp := fixtureResponse(r, 503, "")
		resp.Header.Set("Retry-After", time.Now().UTC().Add(time.Minute).Format(http.TimeFormat))
		return resp, nil
	})
	old := publicClient
	defer func() { publicClient = old }()
	publicClient = &http.Client{Transport: archiveTransport(func(r *http.Request) (*http.Response, error) { t.Fatal("unexpected archive request"); return nil, nil })}
	if w := redditPreview(); w.Code != 422 || !strings.Contains(w.Body.String(), "503") {
		t.Fatal(w.Code, w.Body)
	}
	if w := redditPreview(); w.Code != 422 || !strings.Contains(w.Body.String(), "приостановлены") || calls != 1 {
		t.Fatal(w.Code, w.Body, calls)
	}
}
