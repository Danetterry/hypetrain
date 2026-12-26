package main

import (
	"context"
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
			if r.URL.RawQuery != "subreddit=localllama&after=7d&limit=30&sort=desc" {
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
			if r.URL.RawQuery != "subreddit=LocalLLaMA&limit=100" {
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
