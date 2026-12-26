package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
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
	return json.Unmarshal(failure.detail, &body) == nil && strings.HasPrefix(strings.ToLower(strings.TrimSpace(body.Error)), "timeout")
}

// Try the cacheable latest-posts URL first. On an archive timeout, wait and
// bound the database search by date. Keep all attempts on the same route.
func (s Source) archiveData(ctx context.Context, sub string, count int, period time.Duration) ([]byte, error) {
	c, err := sourceClient(s.Proxy)
	if err != nil {
		return nil, err
	}
	base := "https://arctic-shift.photon-reddit.com/api/posts/search?subreddit=" + url.QueryEscape(sub)
	params := "&limit=" + strconv.Itoa(count) + "&sort=desc"
	after := "7d"
	if period == time.Hour {
		after = "1h"
	} else if period == 24*time.Hour {
		after = "1d"
	}
	const attempts = 3
	const pause = 2 * time.Second
	address := base + params
	for remaining := attempts; remaining > 0; remaining-- {
		// Reserve time for retries within the preview deadline.
		timeout := 7 * time.Second
		if deadline, ok := ctx.Deadline(); ok {
			budget := time.Until(deadline) - time.Duration(remaining-1)*pause
			if budget > 0 {
				timeout = min(timeout, budget/time.Duration(remaining))
			}
		}
		attempt, cancel := context.WithTimeout(ctx, timeout)
		data, _, _, err := downloadSource(attempt, c, address)
		cancel()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !archiveTimeout(err) && !errors.Is(err, context.DeadlineExceeded) {
			return data, err
		}
		if remaining == 1 {
			break
		}
		address = base + "&after=" + after + params
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(pause):
		}
	}
	return nil, errors.New("архив не успел выполнить поиск. Повторите проверку через несколько минут")
}

// The archive only receives the public subreddit name, not the user's search,
// bridge credentials or filters. Its ranking is chronological, not Reddit Hot.
func (s Source) redditArchive(ctx context.Context, sub string) (sourceResult, error) {
	count := min(100, max(30, s.Limit))
	period := map[string]time.Duration{"hour": time.Hour, "day": 24 * time.Hour, "week": 7 * 24 * time.Hour, "month": 31 * 24 * time.Hour, "year": 366 * 24 * time.Hour}[s.Params["t"]]
	data, err := s.archiveData(ctx, sub, count, period)
	if err != nil {
		return sourceResult{}, fmt.Errorf("RedditBridge недоступен, резервный источник Arctic Shift: %w", err)
	}
	var response struct {
		Data []archivedPost `json:"data"`
	}
	if json.Unmarshal(data, &response) != nil || response.Data == nil {
		return sourceResult{}, errors.New("RedditBridge недоступен, Arctic Shift не вернул список публикаций")
	}
	result := sourceResult{Title: "Reddit r/" + sub, Warning: "RedditBridge не вернул публикации. Показаны последние записи из Arctic Shift по времени, без рейтинга Reddit. Данные могут запаздывать."}
	score, _ := strconv.Atoi(s.Params["score"])
	comments, _ := strconv.Atoi(s.Params["min_comments"])
	flair := strings.TrimSpace(s.Params["f"])
	cutoff := time.Now().Add(-period).Unix()
	for _, post := range response.Data {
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
		return sourceResult{}, errors.New("RedditBridge недоступен. Среди последних записей Arctic Shift нет совпадений. Проверьте название сабреддита и фильтры.")
	}
	return result, nil
}
