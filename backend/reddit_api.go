package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

type redditAPIConfig struct{ id, secret, agent string }

func redditCredentials() (redditAPIConfig, error) {
	cfg := redditAPIConfig{os.Getenv("REDDIT_API_CLIENT_ID"), os.Getenv("REDDIT_API_CLIENT_SECRET"), os.Getenv("REDDIT_API_USER_AGENT")}
	if os.Getenv("REDDIT_API_APPROVED") != "1" || cfg.id == "" || cfg.secret == "" || strings.TrimSpace(cfg.agent) == "" {
		return redditAPIConfig{}, problem("auth", "Reddit API: настройте одобренное приложение OAuth2 на сервере (см. README)", nil)
	}
	return cfg, nil
}

// A separate, direct client only contacts the two official HTTPS endpoints.
// The access token and secret must never reach a redirect or a public proxy.
type redditAPIState struct {
	gateOnce   sync.Once
	gate       chan struct{}
	token      string
	expires    time.Time
	resume     time.Time
	authResume time.Time
}

var officialReddit redditAPIState

func (state *redditAPIState) fetch(ctx context.Context, cfg redditAPIConfig, c *http.Client, sub string, limit int) (sourceResult, error) {
	// Serialize the shared token and rate-limit state, but don't let a queued
	// request hold a canceled/deadlined preview open behind a slow request.
	state.gateOnce.Do(func() { state.gate = make(chan struct{}, 1) })
	select {
	case state.gate <- struct{}{}:
		defer func() { <-state.gate }()
	case <-ctx.Done():
		return sourceResult{}, ctx.Err()
	}
	if ctx.Err() != nil {
		return sourceResult{}, ctx.Err()
	}
	if time.Now().Before(state.resume) {
		return sourceResult{}, problem("rate_limit", fmt.Sprintf("Reddit API: запросы приостановлены до %s", state.resume.UTC().Format(time.RFC3339)), nil)
	}
	if time.Now().Before(state.authResume) {
		return sourceResult{}, problem("auth", "Reddit API: авторизация отклонена. Проверьте настройки приложения.", nil)
	}
	local := *c
	local.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	do := func(r *http.Request, tokenRequest bool) ([]byte, error) {
		r.Header.Set("User-Agent", cfg.agent)
		r.Header.Set("Accept", "application/json")
		resp, err := local.Do(r)
		if err != nil {
			return nil, problem("", "Reddit API: сбой соединения", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			state.limit(resp)
			// A listing-level 403 may be limited to one private subreddit.
			// Honor explicit Retry-After / rate-limit headers via limit(), but
			// keep the valid app token and do not throttle unrelated listings.
			if resp.StatusCode == http.StatusUnauthorized || tokenRequest && resp.StatusCode == http.StatusForbidden {
				state.token = ""
				state.expires = time.Time{}
				state.authResume = time.Now().Add(time.Minute)
			}
			category := ""
			if !tokenRequest && resp.StatusCode == http.StatusForbidden && time.Now().Before(state.resume) {
				category = "rate_limit"
			}
			return nil, problem(category, fmt.Sprintf("Reddit API: HTTP %d, проверьте доступ и лимиты", resp.StatusCode), &sourceHTTPError{status: resp.StatusCode, retryAfter: resp.Header.Get("Retry-After")})
		}
		state.limit(resp)
		data, err := io.ReadAll(io.LimitReader(resp.Body, (6<<20)+1))
		if err != nil {
			return nil, problem("", "Reddit API: не удалось прочитать ответ", err)
		}
		if len(data) > 6<<20 {
			return nil, problem("parse", "Reddit API: ответ превышает допустимый размер", nil)
		}
		return data, nil
	}
	if state.token == "" || time.Now().Add(30*time.Second).After(state.expires) {
		r, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://www.reddit.com/api/v1/access_token", strings.NewReader("grant_type=client_credentials"))
		if err != nil {
			return sourceResult{}, err
		}
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.SetBasicAuth(cfg.id, cfg.secret)
		data, err := do(r, true)
		if err != nil {
			return sourceResult{}, err
		}
		var token struct {
			Access  string `json:"access_token"`
			Type    string `json:"token_type"`
			Expires int    `json:"expires_in"`
		}
		if json.Unmarshal(data, &token) != nil || token.Access == "" || !strings.EqualFold(token.Type, "bearer") || token.Expires <= 30 || strings.ContainsAny(token.Access, "\r\n") {
			return sourceResult{}, problem("auth", "Reddit API: OAuth2 не выдал действительный токен", nil)
		}
		state.token = token.Access
		state.expires = time.Now().Add(time.Duration(min(token.Expires, 86400)) * time.Second)
		if time.Now().Before(state.resume) {
			return sourceResult{}, problem("rate_limit", "Reddit API: достигнут лимит, повторите позже", nil)
		}
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://oauth.reddit.com/r/"+url.PathEscape(sub)+"/new?raw_json=1&limit="+strconv.Itoa(min(100, max(1, limit))), nil)
	if err != nil {
		return sourceResult{}, err
	}
	r.Header.Set("Authorization", "Bearer "+state.token)
	data, err := do(r, false)
	if err != nil {
		return sourceResult{}, err
	}
	var listing struct {
		Kind string `json:"kind"`
		Data struct {
			Children []struct {
				Kind string `json:"kind"`
				Data struct {
					ID        string  `json:"id"`
					Subreddit string  `json:"subreddit"`
					Title     string  `json:"title"`
					Text      string  `json:"selftext"`
					Permalink string  `json:"permalink"`
					Created   float64 `json:"created_utc"`
					Removed   string  `json:"removed_by_category"`
				} `json:"data"`
			} `json:"children"`
		} `json:"data"`
	}
	if json.Unmarshal(data, &listing) != nil || listing.Kind != "Listing" || listing.Data.Children == nil {
		return sourceResult{}, problem("parse", "Reddit API: не получен список публикаций", nil)
	}
	result := sourceResult{Title: "Reddit r/" + sub}
	for _, child := range listing.Data.Children {
		post := child.Data
		if child.Kind != "t3" || !strings.EqualFold(post.Subreddit, sub) || !redditPostID.MatchString(post.ID) || post.Title == "" || post.Created <= 0 || post.Removed != "" || post.Text == "[removed]" || post.Text == "[deleted]" {
			continue
		}
		link := "https://www.reddit.com/r/" + post.Subreddit + "/comments/" + post.ID + "/"
		if strings.HasPrefix(post.Permalink, "/r/"+post.Subreddit+"/comments/"+post.ID+"/") {
			link = "https://www.reddit.com" + post.Permalink
		}
		// Do not fetch the public HTML page as enrichment; API text is already supplied.
		result.Items = append(result.Items, Item{ID: link, URL: link, Title: stripHTML(post.Title), ContentText: strings.TrimSpace(post.Text), DatePublished: time.Unix(int64(post.Created), 0).UTC().Format(time.RFC3339), skipPageFetch: true})
	}
	if len(result.Items) == 0 {
		return sourceResult{}, problem("empty", "Reddit API: нет доступных публикаций", nil)
	}
	return result, nil
}

func (state *redditAPIState) limit(resp *http.Response) {
	now := time.Now()
	until := time.Time{}
	if value := resp.Header.Get("Retry-After"); value != "" {
		if parsed, err := http.ParseTime(value); err == nil {
			until = parsed
		} else if seconds, err := strconv.ParseUint(value, 10, 32); err == nil {
			until = now.Add(time.Duration(seconds) * time.Second)
		} else {
			until = now.Add(time.Minute)
		}
	}
	remaining, err := strconv.ParseFloat(resp.Header.Get("X-Ratelimit-Remaining"), 64)
	if resp.StatusCode == 429 || (err == nil && remaining < 1) {
		seconds, err := strconv.ParseUint(resp.Header.Get("X-Ratelimit-Reset"), 10, 32)
		if err != nil || seconds == 0 {
			seconds = 60
		}
		reset := now.Add(time.Duration(seconds) * time.Second)
		if reset.After(until) {
			until = reset
		}
	}
	if until.After(state.resume) {
		state.resume = until
	}
}

func (s Source) redditOfficial(ctx context.Context) (sourceResult, error) {
	if s.Proxy != "direct" || !subredditName.MatchString(s.URL) {
		return sourceResult{}, errors.New("Reddit API: укажите сабреддит и прямой маршрут")
	}
	cfg, err := redditCredentials()
	if err != nil {
		return sourceResult{}, err
	}
	return officialReddit.fetch(ctx, cfg, publicClient, s.URL, s.Limit)
}
