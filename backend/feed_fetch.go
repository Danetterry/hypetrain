package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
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

// Only primary GETs are retried. Enrichment, icons and the Reddit archive
// have independent budgets. Never change the requested route on a retry.
func (s Source) fetchFeed(ctx context.Context, c *http.Client, address string) (feedPayload, error) {
	if s.Kind == "hub" || s.Kind == "bridge" {
		// The internal adapter client must not follow a redirect to the public
		// site directly (which would also lose the selected transport).
		local := *c
		local.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			first := via[0].URL
			if len(via) >= 5 || first.Scheme != req.URL.Scheme || first.Host != req.URL.Host {
				return http.ErrUseLastResponse
			}
			return nil
		}
		c = &local
	}
	for attempt := 0; ; attempt++ {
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
		const pause = 750 * time.Millisecond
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
					return fmt.Errorf("Сервис %s недоступен. Проверьте сеть и запуск контейнера: docker compose%s up -d %s", name, profile, name)
				}
			}
			return fmt.Errorf("%s недоступен. Проверьте адрес, DNS и запуск сервиса", label)
		}
	}
	if s.Proxy == "xray" || s.Proxy == "" && currentProxy().config.Mode == "xray" {
		label += " через Xray"
	}
	var failure *sourceHTTPError
	if errors.As(err, &failure) {
		if s.Bridge == "RedditBridge" && failure.stopReddit() {
			return fmt.Errorf("%s (RedditBridge): %w", label, failure)
		}
		hint := ""
		if s.Kind == "hub" && strings.HasPrefix(s.URL, "/twitter/") {
			hint = ". Проверьте маршрут и доступ RSSHub к публичным публикациям X/Twitter"
		}
		return fmt.Errorf("%s: HTTP %d%s", label, failure.status, hint)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%s: истекло время ожидания: %w", label, err)
	}
	// url.Error includes the full request URL, possibly including private parameters.
	var request *url.Error
	if errors.As(err, &request) {
		if adapter {
			return fmt.Errorf("%s: сбой соединения. Проверьте адаптер и выбранное подключение", label)
		}
		return fmt.Errorf("%s: %w", label, request.Err)
	}
	return err
}
