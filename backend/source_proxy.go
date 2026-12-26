package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
)

// A source stores only an opaque reference, never the proxy URL or credentials.
type proxyOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

func (p *proxyState) fixedOptions() ([]proxyOption, map[string]string) {
	var options []proxyOption
	routes := map[string]string{}
	for _, raw := range strings.Fields(strings.ReplaceAll(p.config.Fixed, ",", " ")) {
		u := proxyURL(raw, false)
		if u == nil || u.Scheme == "tor" {
			continue
		}
		u.User = nil
		id := fmt.Sprintf("fixed:%x", sha256.Sum256([]byte(u.Scheme+"://"+u.Host)))
		if _, ok := routes[id]; ok {
			continue
		}
		routes[id] = raw
		options = append(options, proxyOption{id, fmt.Sprintf("%s · сервер %d", strings.ToUpper(u.Scheme), len(options)+1)})
	}
	return options, routes
}

func (p *proxyState) route(mode string) (*http.Client, error) {
	switch mode {
	case "":
		return p.client, nil
	case "direct":
		return publicClient, nil
	case "tor", "proxy", "xray":
		if mode == p.config.Mode {
			return p.client, nil
		}
		p.routesMu.Lock()
		defer p.routesMu.Unlock()
		if c := p.routes[mode]; c != nil {
			return c, nil
		}
		cfg := p.config
		cfg.Mode = mode
		c, _, err := cfg.build()
		if err != nil {
			return nil, err
		}
		if p.routes == nil {
			p.routes = make(map[string]*http.Client)
		}
		p.routes[mode] = c
		return c, nil
	}
	if strings.HasPrefix(mode, "fixed:") {
		_, routes := p.fixedOptions()
		if raw, ok := routes[mode]; ok {
			return feedClient(publicClient, raw, "")
		}
	}
	return nil, errors.New("выбранный прокси недоступен. Выберите другой в настройках фида")
}

// Once a feed requests Tor, keep its daemon available across global route changes.
// The next process start is lazy again. Only proxyLock protects this flag.
var feedTorStarted bool

func sourceClient(mode string) (*http.Client, error) {
	if mode != "tor" || os.Getenv("TOR_CONFIG_DIR") == "" {
		return currentProxy().route(mode)
	}
	proxyLock.Lock()
	defer proxyLock.Unlock()
	p := currentProxy()
	c, err := p.route(mode)
	if err != nil {
		return nil, err
	}
	if !feedTorStarted && p.config.Mode != "tor" {
		cfg := p.config
		cfg.Mode = "tor"
		_, lines, err := cfg.build()
		if err != nil {
			return nil, err
		}
		if err = writeTorConfig(lines); err != nil {
			return nil, errors.New("не удалось запустить Tor")
		}
		p.torConfig = lines
	}
	feedTorStarted = true
	return c, nil
}

func (s Source) adapterBase(base string) string {
	if s.Proxy == "" {
		return base
	}
	if s.Kind == "hub" {
		return "http://rsshub-" + s.Proxy + ":1200"
	}
	return "http://rss-bridge-" + s.Proxy
}
