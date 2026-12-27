package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

var subredditName = regexp.MustCompile(`^[A-Za-z0-9_]{2,21}$`)
var redditPostID = regexp.MustCompile(`^[a-z0-9]+$`)

func (s Source) redditSubreddit() string {
	if s.Kind != "bridge" || s.Bridge != "RedditBridge" || s.Params["rs"] != "" || s.Params["u"] != "" {
		return ""
	}
	sub := strings.TrimPrefix(strings.Trim(strings.TrimSpace(s.Params["r"]), "/"), "r/")
	if !subredditName.MatchString(sub) {
		return ""
	}
	return sub
}

type archivedPost struct {
	ID        string `json:"id"`
	Subreddit string `json:"subreddit"`
	Author    string `json:"author"`
	Title     string `json:"title"`
	Text      string `json:"selftext"`
	Permalink string `json:"permalink"`
	Flair     string `json:"link_flair_text"`
	Score     int    `json:"score"`
	Comments  int    `json:"num_comments"`
	Created   int64  `json:"created_utc"`
	Removed   string `json:"removed_by_category"`
}

func archiveTimeout(err error) bool {
	var failure *sourceHTTPError
	if !errors.As(err, &failure) || failure.status != http.StatusUnprocessableEntity {
		return false
	}
	var body struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(failure.detail, &body) != nil {
		return false
	}
	msg := strings.ToLower(strings.TrimSpace(body.Error))
	return strings.HasPrefix(msg, "timeout") || strings.HasPrefix(msg, "query timed out")
}

func (e *sourceHTTPError) stopReddit() bool {
	return e.status == 401 || e.status == 403 || e.status == 429 || e.retryAfter != ""
}

// Rate limits are shared by feeds. Do not sleep through a preview
// deadline or let the next scheduled feed immediately retry the same archive.
var archiveResume, bridgeResume atomic.Int64

func (e *sourceHTTPError) pauseReddit(resume *atomic.Int64, now time.Time) {
	if e.status != 429 && e.retryAfter == "" {
		return
	}
	value := cmp.Or(e.retryAfter, e.reset)
	until, err := http.ParseTime(value)
	if err != nil {
		seconds, err := strconv.ParseUint(value, 10, 32)
		if err != nil {
			seconds = 60
		}
		until = now.Add(time.Duration(seconds) * time.Second)
	}
	for old := resume.Load(); old < until.UnixNano(); old = resume.Load() {
		if resume.CompareAndSwap(old, until.UnixNano()) {
			break
		}
	}
}

// Retry with progressively smaller chronological queries on the same route.
func (s Source) archiveData(ctx context.Context, sub string, count int, period time.Duration) ([]byte, error) {
	c, err := sourceClient(s.Proxy)
	if err != nil {
		return nil, err
	}
	base := "https://arctic-shift.photon-reddit.com/api/posts/search?subreddit=" + url.QueryEscape(sub)

	after := "7d"
	if period == time.Hour {
		after = "1hour"
	} else if period == 24*time.Hour {
		after = "1d"
	}
	// A cached 301 can point back to the exact same URL. Stop before
	// repeating a request, without changing redirect policy for other feeds.
	client := *c
	loop := errors.New("архив зациклил перенаправление. Повторите проверку позже")
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		for _, prev := range via {
			if req.URL.String() == prev.URL.String() {
				return loop
			}
		}
		if c.CheckRedirect != nil {
			return c.CheckRedirect(req, via)
		}
		if len(via) >= 6 {
			return loop
		}
		return nil
	}

	slow := problem("timeout", "Архив не успел ответить. Повторите проверку через несколько минут", nil)
	limits := []int{count, min(count/2, 25), 5}
	for attemptIndex, limit := range limits {
		if until := time.Unix(0, archiveResume.Load()); time.Now().Before(until) {
			return nil, problem("rate_limit", fmt.Sprintf("Запросы к архиву приостановлены до %s", until.UTC().Format(time.RFC3339)), nil)
		}
		address := base
		if attemptIndex > 0 {
			address += "&after=" + after
		}
		address += "&limit=" + strconv.Itoa(limit) + "&sort=desc"
		// Allow a slow proxy to connect. Only retry while there is time
		// left, and leave the preview handler time to send its response.
		timeout := 10 * time.Second
		if deadline, ok := ctx.Deadline(); ok {
			timeout = min(timeout, time.Until(deadline)-500*time.Millisecond)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if timeout < time.Second {
				return nil, slow
			}
		}
		attempt, cancel := context.WithTimeout(ctx, timeout)
		data, _, _, err := downloadSource(attempt, &client, address)
		cancel()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var failure *sourceHTTPError
		pause := time.Duration(attemptIndex+1) * time.Second
		switch {
		case err == nil:
			return data, nil
		case errors.As(err, &failure) && failure.stopReddit():
			failure.pauseReddit(&archiveResume, time.Now())
			return nil, err
		case archiveTimeout(err), errors.Is(err, context.DeadlineExceeded):
			err = slow
			pause = 2 * time.Second
		case errors.Is(err, loop):
			err = loop
		case failure != nil && failure.status == 500, retryFeed(err):
			// Transient server or transport failure.
		default:
			return nil, err
		}
		if deadline, ok := ctx.Deadline(); attemptIndex == len(limits)-1 || ok && time.Until(deadline) < pause+1500*time.Millisecond {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(pause):
		}
	}
	return nil, slow
}

// The archive only receives the public subreddit name, not the user's search,
// bridge credentials or filters. Its ranking is chronological, not Reddit Hot.
func (s Source) redditArchive(ctx context.Context, sub string) (sourceResult, error) {
	count := min(100, max(30, s.Limit))
	period := map[string]time.Duration{"hour": time.Hour, "day": 24 * time.Hour, "week": 7 * 24 * time.Hour, "month": 31 * 24 * time.Hour, "year": 366 * 24 * time.Hour}[s.Params["t"]]
	data, err := s.archiveData(ctx, sub, count, period)
	if err != nil {
		var status *sourceHTTPError
		if errors.As(err, &status) && status.status >= 500 && !status.stopReddit() {
			return sourceResult{}, problem("", "RedditBridge недоступен, резервный источник Arctic Shift: "+status.Error()+". Повторите проверку позже или настройте Reddit OAuth в RSS-Bridge.", err)
		}
		var response *sourceHTTPError
		if errors.As(err, &response) {
			return sourceResult{}, problem("", "RedditBridge недоступен, резервный источник Arctic Shift: "+response.Error(), err)
		}
		return sourceResult{}, problem("", "RedditBridge недоступен, резервный источник Arctic Shift: "+safeSourceMessage(err), err)
	}
	var response struct {
		Data []archivedPost `json:"data"`
	}
	if json.Unmarshal(data, &response) != nil || response.Data == nil {
		return sourceResult{}, problem("parse", "RedditBridge недоступен, Arctic Shift не вернул список публикаций", nil)
	}
	result := sourceResult{Title: "Reddit r/" + sub, Warning: "RedditBridge не вернул публикации. Показаны последние записи из Arctic Shift по времени, без рейтинга Reddit. Данные могут запаздывать."}
	score, _ := strconv.Atoi(s.Params["score"])
	comments, _ := strconv.Atoi(s.Params["min_comments"])
	flair := strings.TrimSpace(s.Params["f"])
	cutoff := time.Now().Add(-period).Unix()
	// Apply the local limit to the newest entries first.
	slices.SortStableFunc(response.Data, func(a, b archivedPost) int { return cmp.Compare(b.Created, a.Created) })
	for _, post := range response.Data[:min(count, len(response.Data))] {
		if !strings.EqualFold(post.Subreddit, sub) || !redditPostID.MatchString(post.ID) || post.Title == "" || post.Removed != "" || post.Text == "[removed]" || post.Text == "[deleted]" {
			continue
		}
		if period > 0 && post.Created < cutoff || score > 0 && post.Score < score || comments > 0 && post.Comments < comments || flair != "" && !strings.EqualFold(flair, post.Flair) {
			continue
		}
		if search := strings.TrimSpace(s.Params["search"]); search != "" && !matchesWords(search, strings.ToLower(post.Title+" "+post.Text)) {
			continue
		}
		path := "/r/" + post.Subreddit + "/comments/" + post.ID + "/"
		if strings.HasPrefix(post.Permalink, path) {
			path = post.Permalink
		}
		link := "https://www.reddit.com" + path
		it := Item{ID: link, URL: link, Title: stripHTML(post.Title), ContentText: strings.TrimSpace(post.Text), DatePublished: time.Unix(post.Created, 0).UTC().Format(time.RFC3339)}
		if post.Author != "" {
			setAuthor(&it, post.Author)
		}
		result.Items = append(result.Items, it)
	}
	if len(result.Items) == 0 {
		return sourceResult{}, problem("empty", "RedditBridge недоступен. Среди последних записей Arctic Shift нет совпадений. Проверьте название сабреддита и фильтры.", nil)
	}
	if published, err := time.Parse(time.RFC3339, result.Items[0].DatePublished); err == nil {
		result.Warning += " Самая свежая полученная запись: " + published.UTC().Format("2006-01-02 15:04 UTC") + "."
	}
	return result, nil
}
