package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"syscall"
	"time"
)

type feedPayload struct {
	data   []byte
	base   *url.URL
	mime   string
	bridge sourceResult
}

// Internal adapter requests must not follow a redirect to a public site,
// which would bypass the selected transport.
func internalAdapterClient(c *http.Client) *http.Client {
	local := *c
	local.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		first := via[0].URL
		if len(via) >= 5 || first.Scheme != req.URL.Scheme || first.Host != req.URL.Host {
			return http.ErrUseLastResponse
		}
		return nil
	}
	return &local
}

// Only primary GETs are retried. Enrichment, icons and the Reddit archive
// have independent budgets. Never change the requested route on a retry.
func (s Source) fetchFeed(ctx context.Context, c *http.Client, address string) (feedPayload, error) {
	if s.Kind == "hub" || s.Kind == "bridge" {
		c = internalAdapterClient(c)
	}
	for attempt := 0; ; attempt++ {
		// A healthy but slow response must be allowed the entire caller budget.
		// Retry only if the first attempt actually fails with time remaining.
		attemptCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		data, base, mime, err := downloadSource(attemptCtx, c, address)
		cancel()
		payload := feedPayload{data: data, base: base, mime: mime}
		if err == nil && s.Kind == "bridge" {
			payload.bridge, err = readBridge(data, base)
		}
		if err == nil {
			return payload, nil
		}
		if ctx.Err() != nil {
			return feedPayload{}, s.feedError(address, ctx.Err())
		}
		pause := 750 * time.Millisecond
		// A route-level 503 can be a configuration failure, not a transport failure.
		var failure *sourceHTTPError
		if s.Kind == "hub" && errors.As(err, &failure) && failure.status == 503 {
			if hubFailureKind(failure.detail) != "" {
				return feedPayload{}, s.feedError(address, err)
			}
			pause = 2 * time.Second
		}
		deadline, limited := ctx.Deadline()
		if attempt > 0 || !retryFeed(err) || (limited && time.Until(deadline) < pause+time.Second) {
			return feedPayload{}, s.feedError(address, err)
		}
		select {
		case <-ctx.Done():
			return feedPayload{}, s.feedError(address, ctx.Err())
		case <-time.After(pause):
		}
	}
}

func retryFeed(err error) bool {
	var status *sourceHTTPError
	if errors.As(err, &status) {
		return status.retryAfter == "" && status.status >= 502 && status.status <= 504
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return dns.IsTemporary || dns.IsTimeout
	}
	var network net.Error
	return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, errProxyUnavailable) || errors.As(err, &network) && network.Timeout()
}

func (s Source) feedError(address string, err error) error {
	if errors.Is(err, context.Canceled) {
		return err
	}
	adapter := s.Kind == "hub" || s.Kind == "bridge"
	label := "Источник"
	if adapter {
		label = "RSSHub"
		if s.Kind == "bridge" {
			label = "RSS-Bridge"
		}
		var dns *net.DNSError
		if errors.As(err, &dns) && dns.IsNotFound || errors.Is(err, syscall.ECONNREFUSED) {
			u, parseErr := url.Parse(address)
			if parseErr == nil {
				name := u.Hostname()
				for _, mode := range adapterModes {
					suffix := ""
					if mode != "" {
						suffix = "-" + mode
					}
					if name != "rsshub"+suffix && name != "rss-bridge"+suffix {
						continue
					}
					profile := ""
					if mode == "direct" || mode == "tor" {
						profile = " --profile feed-" + mode
					}
					return problem("", fmt.Sprintf("Сервис %s недоступен. Проверьте сеть и запуск контейнера: docker compose%s up -d %s", name, profile, name), err)
				}
			}
			return problem("", fmt.Sprintf("%s недоступен. Проверьте адрес, DNS и запуск сервиса", label), err)
		}
	}
	if s.Proxy == "xray" || s.Proxy == "" && currentProxy().config.Mode == "xray" {
		label += " через Xray"
	}
	var failure *sourceHTTPError
	if errors.As(err, &failure) {
		if s.Bridge == "RedditBridge" && failure.stopReddit() {
			return problem("", fmt.Sprintf("%s (RedditBridge): %v", label, failure), err)
		}
		hint := ""
		if s.Kind == "hub" && strings.HasPrefix(s.URL, "/twitter/") {
			switch hubFailureKind(failure.detail) {
			case "credentials":
				hint = ". RSSHub сообщает об отсутствующей или недействительной авторизации X. Настройте разрешённый Developer API; повтор не поможет"
			case "limited":
				hint = ". RSSHub сообщает об ограничении частоты запросов X. Проверьте лимиты API"
			case "access":
				hint = ". RSSHub сообщает об отказе в доступе X. Проверьте разрешение на использование API"
			default:
				hint = ". Проверьте состояние контейнера RSSHub, выбранное подключение и доступ X к официальному API. HTTP 503 может быть ошибкой самого X или адаптера"
			}
		}
		return problem("", fmt.Sprintf("%s: HTTP %d%s", label, failure.status, hint), err)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return problem("", fmt.Sprintf("%s: истекло время ожидания", label), err)
	}
	// url.Error includes the full request URL, possibly including private parameters.
	var request *url.Error
	if errors.As(err, &request) {
		if adapter {
			return problem("", fmt.Sprintf("%s: сбой соединения. Проверьте адаптер и выбранное подключение", label), err)
		}
		return problem("", fmt.Sprintf("%s: %s", label, diagnoseSource(err).message), err)
	}
	return err
}

// Only match an explicit upstream HTTP diagnostic, not an arbitrary number
// in a URL, account ID or article. Common adapter bodies are JSON or text.
var hubStatus = regexp.MustCompile(`(?i)(?:"(?:status|status_?code)"\s*:\s*"?|\b(?:http(?:/[12](?:\.\d+)?)?|status(?:[ _-]*code)?|request failed with code)[ :=]+)(401|403|429)\b`)

// Only classify known error text; never expose the body, URL, stack or token.
func hubFailureKind(body []byte) string {
	detail := strings.ToLower(string(body))
	if strings.Contains(detail, "confignotfounderror") || strings.Contains(detail, "need twitter credentials") || strings.Contains(detail, "lack of relevant config") || strings.Contains(detail, "invalid credentials") || strings.Contains(detail, "401 unauthorized") {
		return "credentials"
	}
	if strings.Contains(detail, "429 too many requests") || strings.Contains(detail, "rate limit") {
		return "limited"
	}
	if strings.Contains(detail, "403 forbidden") {
		return "access"
	}
	if m := hubStatus.FindStringSubmatch(detail); len(m) != 0 {
		switch m[1] {
		case "401":
			return "credentials"
		case "403":
			return "access"
		case "429":
			return "limited"
		}
	}
	return ""
}
