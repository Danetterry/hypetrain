package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"slices"
	"strings"
	"time"
)

var (
	coreModes     = []string{"", "xray", "proxy"}
	optionalModes = []string{"direct", "tor"}
	adapterModes  = slices.Concat(coreModes, optionalModes)
)

// Only the Compose adapters can use this listener. Never register it on
// the application mux or publish its port. Adapter-specific env overrides
// bypass this listener entirely.
func adapterRoute(ctx context.Context, source string) (string, bool) {
	return resolveAdapter(ctx, source, net.DefaultResolver.LookupIP)
}

func resolveAdapter(ctx context.Context, source string, lookup func(context.Context, string, string) ([]net.IP, error)) (string, bool) {
	host, _, err := net.SplitHostPort(source)
	if err != nil {
		return "", false
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsPrivate() {
		return "", false
	}
	// Do not wait for a slow sibling before looking up the selected adapter.
	// Skip optional profile DNS entirely on a core match, but reserve half
	// the deadline for optional adapters if a core service is missing.
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	first, stop := context.WithTimeout(ctx, time.Until(deadline)/2)
	mode, ok := matchAdapter(first, ip, coreModes, lookup)
	stop()
	if ok {
		return mode, true
	}
	return matchAdapter(ctx, ip, optionalModes, lookup)
}

func matchAdapter(ctx context.Context, ip net.IP, modes []string, lookup func(context.Context, string, string) ([]net.IP, error)) (string, bool) {
	if ctx.Err() != nil {
		return "", false
	}
	type result struct {
		mode  string
		match bool
	}
	results := make(chan result, 2*len(modes))
	for _, mode := range modes {
		for _, service := range []string{"rsshub", "rss-bridge"} {
			if mode != "" {
				service += "-" + mode
			}
			go func() {
				addrs, err := lookup(ctx, "ip", service)
				results <- result{mode, err == nil && slices.ContainsFunc(addrs, ip.Equal)}
			}()
		}
	}
	for range cap(results) {
		select {
		case <-ctx.Done():
			return "", false
		case r := <-results:
			if r.match {
				return r.mode, true
			}
		}
	}
	return "", false
}

func adapterDial(ctx context.Context, c *http.Client, address string, https bool) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || (https && port != "443") || (!https && port != "80") {
		return nil, errors.New("invalid destination")
	}
	p, proxied := c.Transport.(*feedProxies)
	if !proxied {
		return (&net.Dialer{Timeout: 6 * time.Second, ControlContext: checkDestination}).DialContext(ctx, "tcp", address)
	}
	target, err := targetHost(ctx, host, len(p.fixed) > 0 && p.fixed[0].Scheme == "tor")
	if err != nil {
		return nil, err
	}
	pool := p.candidates(ctx, https)
	for _, u := range pool {
		timeout := 4 * time.Second
		if len(pool) == 1 {
			timeout = 18 * time.Second
		}
		attempt, cancel := context.WithTimeout(ctx, timeout)
		conn, err := tunnel(attempt, u, net.JoinHostPort(target, port))
		cancel()
		if err == nil {
			return conn, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, errors.New("no available route")
}

func adapterProxy(w http.ResponseWriter, r *http.Request) {
	mode, ok := adapterRoute(r.Context(), r.RemoteAddr)
	if !ok {
		http.Error(w, "forbidden", 403)
		return
	}
	c, err := sourceClient(mode)
	if err != nil {
		http.Error(w, "no available route", 502)
		return
	}
	if r.Method != http.MethodConnect {
		if r.URL.Scheme != "http" || !webURL(r.URL) || !strings.EqualFold(r.Host, r.URL.Host) {
			http.Error(w, "invalid request", 400)
			return
		}
		proxy := &httputil.ReverseProxy{
			Rewrite: func(req *httputil.ProxyRequest) { req.Out.Host = req.Out.URL.Host },
			Transport: &http.Transport{DisableKeepAlives: true, ResponseHeaderTimeout: 30 * time.Second, DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				return adapterDial(ctx, c, address, false)
			}},
			ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) { http.Error(w, "no available route", 502) },
		}
		proxy.ServeHTTP(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 22*time.Second)
	defer cancel()
	upstream, err := adapterDial(ctx, c, r.Host, true)
	if err != nil {
		http.Error(w, "no available route", 502)
		return
	}
	defer upstream.Close()
	downstream, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer downstream.Close()
	deadline := time.Now().Add(3 * time.Minute)
	downstream.SetDeadline(deadline)
	upstream.SetDeadline(deadline)
	if _, err = io.WriteString(downstream, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	go func() { io.Copy(upstream, rw.Reader); upstream.Close() }()
	io.Copy(downstream, upstream)
}
