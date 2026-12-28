package main

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Exercise the actual 23s preview entry point. Every attempt takes 13s:
// splitting the deadline in two makes a healthy resource permanently fail.
func TestRSSHubPreviewSlowEveryTime(t *testing.T) {
	calls := 0
	mockAdapter(t, func(r *http.Request) (*http.Response, error) {
		calls++
		select {
		case <-time.After(13 * time.Second):
			return fixtureResponse(r, http.StatusOK, twitterFixture), nil
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	})
	w := httptest.NewRecorder()
	previewSource(w, httptest.NewRequest("POST", "/api/feeds/preview", strings.NewReader(`{"kind":"hub","url":"/test/slow","proxy":"xray"}`)), "")
	if w.Code != 200 || calls != 1 || !strings.Contains(w.Body.String(), `"count":1`) {
		t.Fatalf("status=%d requests=%d response=%s", w.Code, calls, w.Body)
	}
}

func TestRSSHubOuter503InnerStatus(t *testing.T) {
	const marker = "synthetic-private-marker"
	for _, tc := range []struct{ detail, category string }{
		{"403 Forbidden", "auth"}, {"Request failed with status code 403", "auth"},
		{"HTTP/2 429", "rate_limit"}, {`{"statusCode":429}`, "rate_limit"},
	} {
		t.Run(tc.detail, func(t *testing.T) {
			calls := 0
			mockAdapter(t, func(r *http.Request) (*http.Response, error) {
				calls++
				return fixtureResponse(r, 503, tc.detail+" "+marker), nil
			})
			w := httptest.NewRecorder()
			previewSource(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"kind":"hub","url":"/twitter/user/test","proxy":"xray"}`)), "")
			e := feedJournal.snapshot()[0]
			if calls != 1 || w.Code != 422 || e.Outcome != "error" || e.Operation != "preview" || e.Category != tc.category || e.HTTPStatus != 503 || strings.Contains(w.Body.String()+e.Message+e.Action, marker) {
				t.Fatal(calls, w.Code, e)
			}
		})
	}
	if hubFailureKind([]byte("GET /users/403/items/429, upstream port 403")) != "" {
		t.Fatal("ordinary numbers mistaken for nested HTTP status")
	}
}

func TestRedditForbiddenScope(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		headers map[string]string
		global  bool
	}{
		{"private subreddit", 403, nil, false},
		{"403 retry-after", 403, map[string]string{"Retry-After": "60"}, true},
		{"403 exhausted quota", 403, map[string]string{"X-Ratelimit-Remaining": "0", "X-Ratelimit-Reset": "70"}, true},
		{"429 without headers", 429, nil, true},
		{"401 invalid token", 401, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var state redditAPIState
			token, first, second := 0, 0, 0
			cfg := redditAPIConfig{"id", "secret", "test"}
			c := &http.Client{Transport: archiveTransport(func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case "/api/v1/access_token":
					token++
					return fixtureResponse(r, 200, `{"access_token":"fixture","token_type":"bearer","expires_in":3600}`), nil
				case "/r/Private/new":
					first++
					resp := fixtureResponse(r, tc.status, "hidden")
					for k, v := range tc.headers {
						resp.Header.Set(k, v)
					}
					return resp, nil
				case "/r/Public/new":
					second++
					if r.Header.Get("Authorization") != "Bearer fixture" {
						t.Fatal("token changed")
					}
					return fixtureResponse(r, 200, `{"kind":"Listing","data":{"children":[{"kind":"t3","data":{"id":"a1","subreddit":"Public","title":"Available","created_utc":1700000000}}]}}`), nil
				default:
					t.Fatalf("unexpected HTTP request %s", r.URL)
					return nil, nil
				}
			})}
			_, err := state.fetch(t.Context(), cfg, c, "Private", 1)
			if err == nil || strings.Contains(err.Error(), "hidden") {
				t.Fatal("missing or unsafe refusal")
			}
			d := diagnoseSource(err)
			if (tc.status == 403 || tc.status == 429) && ((d.category == "rate_limit") != tc.global || d.status != tc.status) {
				t.Fatal("incorrect diagnosis", d)
			}
			got, err := state.fetch(t.Context(), cfg, c, "Public", 1)
			if token != 1 || first != 1 || tc.global && (err == nil || second != 0) || !tc.global && (err != nil || second != 1 || len(got.Items) != 1) {
				t.Fatal(tc, token, first, second, got, err)
			}
		})
	}
}

func TestRedditTokenEndpoint403StillCoolsDown(t *testing.T) {
	calls := 0
	var state redditAPIState
	c := &http.Client{Transport: archiveTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Path != "/api/v1/access_token" {
			t.Fatal("requested a listing after app denial")
		}
		return fixtureResponse(r, 403, "private body"), nil
	})}
	for _, sub := range []string{"One", "Two"} {
		if _, err := state.fetch(t.Context(), redditAPIConfig{"id", "secret", "agent"}, c, sub, 1); err == nil {
			t.Fatal("unexpected success")
		}
	}
	if calls != 1 {
		t.Fatal(calls)
	}
}

func TestRSSHubResolveDiagnostics(t *testing.T) {
	const secret = "resolution-private-marker"
	for _, tc := range []struct {
		name     string
		status   int
		failure  error
		body     string
		category string
		http     int
	}{
		{"unavailable", 503, nil, secret, "http", 503}, {"denied", 403, nil, secret, "auth", 403},
		{"dns", 0, &net.DNSError{Name: secret, IsNotFound: true}, "", "dns", 0},
		{"malformed", 200, nil, "not-json " + secret, "parse", 0}, {"empty null", 200, nil, "null", "parse", 0},
		{"upstream error", 0, errors.New(secret), "", "internal", 0}, {"empty match", 200, nil, "{}", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mockAdapter(t, func(r *http.Request) (*http.Response, error) {
				if r.URL.Path != "/api/radar/rules" {
					t.Fatal("wrong endpoint", r.URL.Path)
				}
				if tc.failure != nil {
					return nil, tc.failure
				}
				return fixtureResponse(r, tc.status, tc.body), nil
			})
			w := httptest.NewRecorder()
			resolveSource(w, httptest.NewRequest("GET", "/api/resolve?url="+secret, nil), "http://"+secret+".invalid")
			e := feedJournal.snapshot()[0]
			if e.Operation != "resolve" || e.Source != "rsshub" || e.Category != tc.category || e.HTTPStatus != tc.http {
				t.Fatal(e)
			}
			if strings.Contains(w.Body.String()+e.Message+e.Action, secret) {
				t.Fatal("leaked private marker")
			}
			if tc.category == "" {
				if w.Code != 200 || strings.TrimSpace(w.Body.String()) != "[]" || e.Outcome != "ok" {
					t.Fatal(w.Code, w.Body, e)
				}
			} else if w.Code != 502 || e.Outcome != "error" {
				t.Fatal(w.Code, e)
			}
		})
	}
}
