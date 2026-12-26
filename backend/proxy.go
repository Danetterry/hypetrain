package main

import (
	"bufio"
	"context"
	crand "crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/proxy"
)

// Only the public feed client uses this pool. Discovery always uses the original
// direct client, with its destination checks and redirect limit.
type feedProxies struct {
	fixed      []*url.URL
	list       string
	direct     *http.Client
	mu         sync.Mutex
	refreshMu  sync.Mutex
	refresh    time.Time
	listFailed bool
	lastResult string
	listed     []*url.URL
	preferred  *url.URL
}

func proxyURL(raw string, listed bool) *url.URL {
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil
	}
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil || port == 0 {
		return nil
	}
	if u.Scheme != "http" && u.Scheme != "socks5" && u.Scheme != "tor" {
		return nil
	}
	if listed && (u.User != nil || u.Scheme == "tor" || !publicIP(net.ParseIP(u.Hostname()))) {
		return nil
	}
	return u
}

func feedClient(direct *http.Client, fixed, list string) (*http.Client, error) {
	if fixed == "" && list == "" {
		return direct, nil
	}
	p := &feedProxies{direct: direct, list: list}
	for _, raw := range strings.Fields(strings.ReplaceAll(fixed, ",", " ")) {
		u := proxyURL(raw, false)
		if u == nil {
			return nil, errors.New("проверьте адрес прокси в FEED_PROXIES")
		}
		p.fixed = append(p.fixed, u)
	}
	if list != "" {
		u, err := url.Parse(list)
		if err != nil || !webURL(u) || u.Scheme != "https" {
			return nil, errors.New("FEED_PROXY_LIST должен быть HTTPS-адресом")
		}
	} else if len(p.fixed) == 0 {
		return nil, errors.New("пустой список FEED_PROXIES")
	}
	for _, u := range p.fixed {
		if u.Scheme == "tor" && (list != "" || len(p.fixed) != 1) {
			return nil, errors.New("Tor нельзя смешивать с другими прокси")
		}
	}
	return &http.Client{Transport: p, Timeout: 22 * time.Second, CheckRedirect: direct.CheckRedirect}, nil
}

func (p *feedProxies) loadList(ctx context.Context) []*url.URL {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", p.list, nil)
	if err != nil {
		return nil
	}
	c := *p.direct
	c.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if r.URL.Scheme != "https" {
			return http.ErrUseLastResponse
		}
		if p.direct.CheckRedirect != nil {
			return p.direct.CheckRedirect(r, via)
		}
		if len(via) >= 6 {
			return http.ErrUseLastResponse
		}
		return nil
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil
	}
	var result []*url.URL
	seen := map[string]bool{}
	scan := bufio.NewScanner(io.LimitReader(resp.Body, 1<<20))
	for scan.Scan() && len(result) < 2048 {
		u := proxyURL(strings.TrimSpace(scan.Text()), true)
		if u != nil && !seen[u.String()] {
			seen[u.String()] = true
			result = append(result, u)
		}
	}
	if scan.Err() != nil {
		return nil
	}
	return result
}

// Keep network I/O outside the state lock: health and fixed routes must not
// wait for a slow list provider. Only one caller refreshes at a time.
func (p *feedProxies) refreshList(ctx context.Context) {
	p.refreshMu.Lock()
	defer p.refreshMu.Unlock()
	if time.Now().Before(p.refresh) || ctx.Err() != nil {
		return
	}
	next := time.Now().Truncate(time.Minute).Add(time.Minute)
	fresh := p.loadList(ctx)
	if ctx.Err() != nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.listFailed = len(fresh) == 0
	if !p.listFailed {
		// Refresh replaces URL pointers even when the endpoint is unchanged.
		if p.preferred != nil && slices.Contains(p.listed, p.preferred) {
			previous := p.preferred
			p.preferred = nil
			for _, u := range fresh {
				if u.Scheme == previous.Scheme && u.Host == previous.Host {
					p.preferred = u
					break
				}
			}
		}
		p.listed = fresh
	}
	p.refresh = next
}

func (p *feedProxies) candidates(ctx context.Context, https bool) []*url.URL {
	if https && p.list != "" {
		p.refreshList(ctx)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	pool := slices.Clone(p.fixed)
	if len(pool) > 3 {
		backups := pool[1:]
		rand.Shuffle(len(backups), func(i, j int) { backups[i], backups[j] = backups[j], backups[i] })
	}
	if i := slices.Index(pool, p.preferred); i > 0 {
		pool[0], pool[i] = pool[i], pool[0]
	}
	if https && len(p.listed) > 0 {
		listed := slices.Clone(p.listed)
		rand.Shuffle(len(listed), func(i, j int) { listed[i], listed[j] = listed[j], listed[i] })
		if i := slices.Index(listed, p.preferred); i > 0 {
			listed[0], listed[i] = listed[i], listed[0]
		}
		// Never put a public endpoint ahead of a configured private one.
		pool = append(pool[:min(3, len(pool))], listed...)
	}
	return pool[:min(4, len(pool))]
}

// This is deliberately a whitelist. Neither URLs nor upstream error messages
// (which may contain credentials) belong in the health response.
func feedProxyStatus(c *http.Client) map[string]any {
	p, ok := c.Transport.(*feedProxies)
	if !ok {
		return map[string]any{"mode": "direct"}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	mode := "auto"
	if len(p.fixed) == 1 && p.list == "" {
		mode = p.fixed[0].Scheme
	}
	return map[string]any{"mode": mode, "fixed": len(p.fixed), "list": p.list != "", "listed": len(p.listed), "list_failed": p.listFailed, "result": p.lastResult}
}

var errPrivateTarget = errors.New("нужен публичный адрес сайта")

// Pin the checked IP inside the tunnel, not in the HTTP Host or TLS name.
// Tor is a separate trusted SOCKS endpoint with remote DNS and internal-address rejection.
func targetHost(ctx context.Context, host string, tor bool) (string, error) {
	if ip := net.ParseIP(host); ip != nil {
		if !publicIP(ip) {
			return "", errPrivateTarget
		}
		return ip.String(), nil
	}
	if tor {
		name := strings.TrimSuffix(strings.ToLower(host), ".")
		if !strings.Contains(name, ".") || strings.ContainsAny(name, ":%") || strings.HasSuffix(name, ".localhost") || strings.HasSuffix(name, ".local") {
			return "", errPrivateTarget
		}
		return host, nil
	}
	ips, err := net.DefaultResolver.LookupIP(ctx, "ip", host)
	if err != nil {
		return "", err
	}
	for _, ip := range ips {
		if !publicIP(ip) {
			return "", errPrivateTarget
		}
	}
	for _, ip := range ips {
		if ip.To4() != nil {
			return ip.String(), nil
		}
	}
	if len(ips) == 0 {
		return "", errPrivateTarget
	}
	return ips[0].String(), nil
}

var errProxyUnavailable = errors.New("не удалось подключиться через выбранный прокси (попыток: 1)")

func (p *feedProxies) RoundTrip(r *http.Request) (*http.Response, error) {
	if !webURL(r.URL) || r.Method != "GET" {
		return nil, errPrivateTarget
	}
	tor := len(p.fixed) > 0 && p.fixed[0].Scheme == "tor"
	host, err := targetHost(r.Context(), r.URL.Hostname(), tor)
	if err != nil {
		return nil, err
	}
	pool := p.candidates(r.Context(), r.URL.Scheme == "https")
	// Tor isolates circuits by SOCKS credentials. A retry without a new
	// isolation key would typically reuse the same failing circuit.
	if tor && pool[0].User == nil {
		retry := *pool[0]
		retry.User = url.UserPassword(crand.Text(), "retry")
		pool = append(pool, &retry)
	}
	for i, u := range pool {
		if r.Context().Err() != nil {
			return nil, r.Context().Err()
		}
		timeout := 4 * time.Second
		if tor && len(pool) > 1 {
			timeout = 9 * time.Second
		} else if len(pool) == 1 && len(p.fixed) > 0 {
			timeout = 18 * time.Second
		}
		transport := &http.Transport{
			DisableKeepAlives:     true,
			TLSHandshakeTimeout:   timeout,
			ResponseHeaderTimeout: timeout,
			DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				_, port, err := net.SplitHostPort(address)
				if err != nil {
					return nil, err
				}
				ctx, cancel := context.WithTimeout(ctx, timeout)
				defer cancel()
				return tunnel(ctx, u, net.JoinHostPort(host, port))
			},
		}
		resp, err := transport.RoundTrip(r)
		if err != nil {
			continue
		}
		if resp.StatusCode >= 502 && resp.StatusCode <= 504 && resp.Header.Get("Retry-After") == "" && i+1 < len(pool) {
			resp.Body.Close()
			continue
		}
		p.mu.Lock()
		if resp.StatusCode < 400 {
			p.preferred = u
			p.lastResult = "ok"
		} else {
			p.lastResult = "HTTP " + strconv.Itoa(resp.StatusCode)
		}
		p.mu.Unlock()
		return resp, nil
	}
	if r.Context().Err() != nil {
		return nil, r.Context().Err()
	}
	p.mu.Lock()
	p.lastResult = "failed"
	if slices.Contains(pool, p.preferred) {
		p.preferred = nil
	}
	p.mu.Unlock()
	switch {
	case tor:
		return nil, errors.New("не удалось загрузить источник через Tor. Проверьте подключение Tor и доступность сайта через эту сеть")
	case len(pool) == 1 && len(p.fixed) == 1:
		return nil, errProxyUnavailable
	case len(pool) == 0 && r.URL.Scheme != "https":
		return nil, errors.New("для HTTP нужен свой прокси: публичный список доступен только для HTTPS")
	case len(pool) == 0:
		return nil, errors.New("не удалось получить пригодные прокси из публичного списка")
	default:
		return nil, errors.New("ни один из выбранных прокси не смог загрузить источник (попыток: " + strconv.Itoa(len(pool)) + "). Проверьте прокси или выберите другой маршрут для фида")
	}
}

func tunnel(ctx context.Context, u *url.URL, target string) (net.Conn, error) {
	d := &net.Dialer{}
	if u.Scheme != "http" {
		var auth *proxy.Auth
		if u.User != nil {
			password, _ := u.User.Password()
			auth = &proxy.Auth{User: u.User.Username(), Password: password}
		}
		socks, err := proxy.SOCKS5("tcp", u.Host, auth, d)
		if err != nil {
			return nil, err
		}
		return socks.(proxy.ContextDialer).DialContext(ctx, "tcp", target)
	}
	conn, err := d.DialContext(ctx, "tcp", u.Host)
	if err != nil {
		return nil, err
	}
	deadline, _ := ctx.Deadline()
	conn.SetDeadline(deadline)
	req := &http.Request{Method: "CONNECT", URL: &url.URL{Opaque: target}, Host: target, Header: make(http.Header)}
	if u.User != nil {
		password, _ := u.User.Password()
		req.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(u.User.Username()+":"+password)))
	}
	if err = req.Write(conn); err == nil {
		reader := bufio.NewReader(io.LimitReader(conn, 32<<10))
		resp, err := http.ReadResponse(reader, req)
		if err == nil && resp.StatusCode == 200 && reader.Buffered() == 0 {
			conn.SetDeadline(time.Time{})
			return conn, nil
		}
	}
	conn.Close()
	return nil, errors.New("прокси не открыл туннель")
}
