package main

import (
	"context"
	"fmt"
	"github.com/jackc/pgx/v5/pgxpool"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func setOfficialReddit(t *testing.T) {
	t.Helper()
	t.Setenv("REDDIT_API_APPROVED", "1")
	t.Setenv("REDDIT_API_CLIENT_ID", "fixture-id")
	t.Setenv("REDDIT_API_CLIENT_SECRET", "fixture-secret")
	t.Setenv("REDDIT_API_USER_AGENT", "Hypetrain/test by fixture")
}

func TestOfficialRedditPreviewAndRefresh(t *testing.T) {
	setOfficialReddit(t)
	old := publicClient
	t.Cleanup(func() { publicClient = old; officialReddit = redditAPIState{} })
	officialReddit = redditAPIState{}
	calls := 0
	publicClient = &http.Client{Transport: archiveTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Header.Get("User-Agent") != "Hypetrain/test by fixture" {
			t.Fatal("missing user-agent")
		}
		switch r.URL.Host {
		case "www.reddit.com":
			id, secret, ok := r.BasicAuth()
			if !ok || id != "fixture-id" || secret != "fixture-secret" || r.Method != "POST" || r.URL.Path != "/api/v1/access_token" {
				t.Fatal("unexpected token request")
			}
			return fixtureResponse(r, 200, `{"access_token":"fixture-token","token_type":"bearer","expires_in":3600}`), nil
		case "oauth.reddit.com":
			if r.Method != "GET" || r.URL.Path != "/r/LocalLLaMA/new" || r.Header.Get("Authorization") != "Bearer fixture-token" {
				t.Fatal("unexpected listing request")
			}
			return fixtureResponse(r, 200, `{"kind":"Listing","data":{"children":[{"kind":"t3","data":{"id":"abc1","subreddit":"LocalLLaMA","title":"Latest","selftext":"Post","created_utc":1800000000.0,"permalink":"/r/LocalLLaMA/comments/abc1/latest/"}},{"kind":"t3","data":{"id":"abc2","subreddit":"LocalLLaMA","title":"Deleted","selftext":"[deleted]","created_utc":1800000000}}]}}`), nil
		default:
			t.Fatal("unexpected destination")
			return nil, nil
		}
	})}
	w := httptest.NewRecorder()
	previewSource(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"kind":"reddit","url":"r/LocalLLaMA","proxy":"direct"}`)), "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"count":1`) || strings.Contains(w.Body.String(), "fixture-token") || calls != 2 {
		t.Fatal(w.Code, w.Body, calls)
	}
	s := Source{Kind: "reddit", URL: "LocalLLaMA", Proxy: "direct"}
	result, _, err := readFeed(t.Context(), "", "", &s)
	if err != nil || len(result.Items) != 1 || calls != 3 || result.Items[0].Title != "Latest" {
		t.Fatal(result, err, calls)
	}
}

func TestOfficialRedditRequiresApprovalAndExplicitRoute(t *testing.T) {
	setOfficialReddit(t)
	for _, route := range []string{"", "xray", "proxy"} {
		s := Source{Kind: "reddit", URL: "LocalLLaMA", Proxy: route}
		if s.validate() == nil {
			t.Fatal("route accepted", route)
		}
	}
	t.Setenv("REDDIT_API_APPROVED", "")
	s := Source{Kind: "reddit", URL: "LocalLLaMA", Proxy: "direct"}
	if s.validate() == nil {
		t.Fatal("unapproved access allowed")
	}
}

func TestOfficialRedditNoFallbackOnThrottleOrRedirect(t *testing.T) {
	for _, status := range []int{302, 401, 403, 429, 503} {
		state := redditAPIState{}
		calls := 0
		c := &http.Client{Transport: archiveTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			if calls == 1 {
				return fixtureResponse(r, 200, `{"access_token":"fixture-token","token_type":"bearer","expires_in":3600}`), nil
			}
			response := fixtureResponse(r, status, "private-body")
			response.Header.Set("Location", "https://example.com")
			response.Header.Set("Retry-After", "120")
			return response, nil
		})}
		_, err := state.fetch(t.Context(), redditAPIConfig{"id", "secret", "agent"}, c, "LocalLLaMA", 30)
		if err == nil || strings.Contains(err.Error(), "private-body") || calls != 2 {
			t.Fatal(status, err, calls)
		}
		_, err = state.fetch(t.Context(), redditAPIConfig{"id", "secret", "agent"}, c, "LocalLLaMA", 30)
		if err == nil || calls != 2 {
			t.Fatal("ignored Retry-After", status, calls)
		}
	}
}

func TestRSSHub503CredentialDiagnosis(t *testing.T) {
	calls := 0
	mockAdapter(t, func(r *http.Request) (*http.Response, error) {
		calls++
		return fixtureResponse(r, 503, "ConfigNotFoundError: includeReplies need Twitter credentials secret-test"), nil
	})
	w := httptest.NewRecorder()
	previewSource(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"kind":"hub","url":"/twitter/user/OpenAI","proxy":"xray"}`)), "")
	if w.Code != 422 || calls != 1 || !strings.Contains(w.Body.String(), "авторизац") || strings.Contains(w.Body.String(), "secret-test") {
		t.Fatal(w.Code, calls, w.Body)
	}
}

// Run only against an explicitly supplied, disposable PostgreSQL instance.
func TestOfficialRedditFeedMigration(t *testing.T) {
	address := os.Getenv("HYPETRAIN_REDDIT_TEST_DB")
	if address == "" {
		t.Skip("needs isolated PostgreSQL test database")
	}
	setOfficialReddit(t)
	ctx := t.Context()
	db, err := pgxpool.New(ctx, address)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	var id, article int
	if err = db.QueryRow(ctx, `INSERT INTO feeds(route,title,source) VALUES('fixture-reddit','Fixture','{"kind":"bridge","bridge":"RedditBridge","params":{"r":"LocalLLaMA"},"proxy":"xray"}') RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRow(ctx, `INSERT INTO articles(feed_id,guid,title,user_rating) VALUES($1,'fixture-post','Old post',4) RETURNING id`, id).Scan(&article); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, `INSERT INTO rating_events(article_id,rating,version) VALUES($1,4,'fixture')`, article); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MEDIA_CACHE_DIR", t.TempDir())
	handler := routes(db, nil, nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/feeds/%d", id), strings.NewReader(`{"source":{"kind":"reddit","url":"r/LocalLLaMA","name":"Fixture","proxy":"direct"},"run":false}`)))
	if w.Code != http.StatusNoContent {
		t.Fatal(w.Code, w.Body)
	}
	var kind, route string
	if err = db.QueryRow(ctx, `SELECT source->>'kind',route FROM feeds WHERE id=$1`, id).Scan(&kind, &route); err != nil || kind != "reddit" || route != "Reddit API/r/localllama" {
		t.Fatal(err, kind, route)
	}
	var count int
	if err = db.QueryRow(ctx, `SELECT count(*) FROM articles a JOIN rating_events e ON e.article_id=a.id WHERE a.id=$1 AND a.feed_id=$2 AND a.guid='fixture-post' AND a.user_rating=4 AND e.rating=4`, article, id).Scan(&count); err != nil || count != 1 {
		t.Fatal(err, count)
	}
}

func TestRSSHubRetryEarlyTimeout(t *testing.T) {
	calls := 0
	c := &http.Client{Transport: archiveTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			return nil, context.DeadlineExceeded // upstream failed before the overall deadline
		}
		return fixtureResponse(r, 200, twitterFixture), nil
	})}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	result, err := (Source{Kind: "hub", Proxy: "xray"}).fetchFeed(ctx, c, "http://rsshub-xray:1200/twitter/user/OpenAI?format=json")
	if err != nil || calls != 2 || len(result.data) == 0 {
		t.Fatal(err, calls)
	}
}
