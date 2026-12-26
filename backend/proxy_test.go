package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestFeedProxyConfig(t *testing.T) {
	if c, err := feedClient(publicClient, "", ""); err != nil || c != publicClient {
		t.Fatal("direct client changed")
	}
	for _, v := range []string{" ", "ftp://bad:123", "proxy:65536", "tor://tor:9050,http://proxy:80"} {
		if _, err := feedClient(publicClient, v, ""); err == nil {
			t.Errorf("accepted %q", v)
		}
	}
	if _, err := feedClient(publicClient, "", "http://example.org/list"); err == nil {
		t.Fatal("insecure list")
	}
}

func TestProxyList(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		fmt.Fprintln(w, "127.0.0.1:8080\n10.0.0.2:1234\n[::1]:8080\nhost:8080\ntor://1.1.1.1:9050\nsocks5://user@1.1.1.1:80\n1.1.1.1:8080\nhttp://1.1.1.1:8080\nsocks5://8.8.8.8:1080")
	}))
	defer srv.Close()
	c, err := feedClient(srv.Client(), "", srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	p := c.Transport.(*feedProxies)
	for range 2 {
		pool := p.candidates(t.Context(), true)
		if len(pool) != 2 {
			t.Fatalf("unexpected candidates: %v", pool)
		}
	}
	if _, err := c.Get("http://1.1.1.1/"); err == nil {
		t.Fatal("public list allowed plaintext")
	}
	if calls.Load() != 1 {
		t.Fatal("list not cached")
	}
}

func TestProxyFailover(t *testing.T) {
	var failed, success atomic.Int32
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { failed.Add(1); w.WriteHeader(502) }))
	defer bad.Close()
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "CONNECT" || r.Host != "1.1.1.1:80" || r.Header.Get("Proxy-Authorization") != "Basic dTpw" {
			t.Error("unexpected CONNECT")
			return
		}
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		fmt.Fprint(conn, "HTTP/1.1 200 OK\r\n\r\n")
		req, err := http.ReadRequest(rw.Reader)
		if err != nil || req.Header.Get("Proxy-Authorization") != "" || req.Host != "1.1.1.1" {
			t.Error("invalid tunneled request")
			return
		}
		success.Add(1)
		fmt.Fprint(conn, "HTTP/1.1 302 Found\r\nLocation: http://127.0.0.1/\r\nContent-Length: 0\r\n\r\n")
	}))
	defer good.Close()
	c, err := feedClient(publicClient, bad.URL+",http://u:p@"+good.Listener.Addr().String(), "")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := c.Get("http://1.1.1.1/feed"); !errors.Is(err, errPrivateTarget) {
			t.Fatalf("private redirect: %v", err)
		}
	}
	if failed.Load() != 1 || success.Load() != 2 {
		t.Fatalf("attempts %d/%d", failed.Load(), success.Load())
	}
}

func TestTorRemoteDNS(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		buf := make([]byte, 260)
		if _, err = io.ReadFull(conn, buf[:3]); err != nil {
			return
		}
		conn.Write([]byte{5, 0})
		if _, err = io.ReadFull(conn, buf[:5]); err != nil || buf[3] != 3 {
			return
		}
		name := buf[:int(buf[4])+2]
		if _, err = io.ReadFull(conn, name); err != nil || string(name[:len(name)-2]) != "feed.invalid" {
			return
		}
		conn.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
		if _, err = http.ReadRequest(bufio.NewReader(conn)); err == nil {
			fmt.Fprint(conn, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok")
		}
	}()
	c, err := feedClient(publicClient, "tor://"+ln.Addr().String(), "")
	if err != nil {
		t.Fatal(err)
	}
	data, _, _, err := downloadSource(context.Background(), c, "http://feed.invalid/")
	if err != nil || string(data) != "ok" {
		t.Fatalf("remote DNS: %v %q", err, data)
	}
}

func TestProxyPriorityAndStatus(t *testing.T) {
	c, err := feedClient(publicClient, "http://user:secret@private.example:80,a:80,b:80,c:80", "https://private.example/list?token=secret")
	if err != nil {
		t.Fatal(err)
	}
	p := c.Transport.(*feedProxies)
	p.refresh = time.Now().Add(time.Hour)
	p.listed = []*url.URL{proxyURL("1.1.1.1:8080", true)}
	p.preferred = p.listed[0]
	pool := p.candidates(t.Context(), true)
	if len(pool) != 4 || pool[0] != p.fixed[0] || pool[3] != p.preferred {
		t.Fatalf("unexpected proxy priority")
	}
	if slices.Contains(p.candidates(t.Context(), false), p.preferred) {
		t.Fatal("public HTTP candidate")
	}
	data, err := json.Marshal(feedProxyStatus(c))
	if err != nil || strings.Contains(string(data), "secret") || strings.Contains(string(data), "private.example") || strings.Contains(string(data), "1.1.1.1") {
		t.Fatal("status must not expose proxy details")
	}
}

func TestTorRetryIsolated(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	c, err := feedClient(publicClient, "tor://"+ln.Addr().String(), "")
	if err != nil {
		t.Fatal(err)
	}
	c.Timeout = 3 * time.Second
	done := make(chan error, 1)
	go func() {
		data, _, _, err := downloadSource(t.Context(), c, "http://feed.invalid/")
		if err == nil && string(data) != "ok" {
			err = errors.New("invalid response")
		}
		done <- err
	}()
	ln.(*net.TCPListener).SetDeadline(time.Now().Add(4 * time.Second))
	for attempt := range 2 {
		conn, err := ln.Accept()
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(3 * time.Second))
		read := func(n int) []byte {
			b := make([]byte, n)
			if _, err := io.ReadFull(conn, b); err != nil {
				t.Fatal(err)
			}
			return b
		}
		methods := read(int(read(2)[1]))
		if attempt == 0 {
			conn.Close() // broken first circuit
			continue
		}
		if !slices.Contains(methods, byte(2)) {
			t.Fatal("retry missing SOCKS isolation")
		}
		conn.Write([]byte{5, 2})
		user := read(int(read(2)[1]))
		pass := read(int(read(1)[0]))
		if len(user) == 0 || len(pass) == 0 {
			t.Fatal("empty isolation key")
		}
		conn.Write([]byte{1, 0})
		h := read(5)
		if h[3] != 3 || string(read(int(h[4]))) != "feed.invalid" {
			t.Fatal("expected remote DNS")
		}
		read(2)
		conn.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
		if _, err := http.ReadRequest(bufio.NewReader(conn)); err != nil {
			t.Fatal(err)
		}
		fmt.Fprint(conn, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestScheduledProxyList(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "1.1.1.1:8080")
	}))
	defer server.Close()
	client, err := feedClient(server.Client(), "", server.URL)
	if err != nil {
		t.Fatal(err)
	}
	state := proxyState{client: publicClient, routes: map[string]*http.Client{"proxy": client}}
	state.refreshLists(context.Background())
	pool := client.Transport.(*feedProxies)
	if len(pool.listed) != 1 || time.Until(pool.refresh) > time.Minute {
		t.Fatal("scheduled refresh did not load list")
	}
	pool.preferred = pool.listed[0]
	pool.refresh = time.Time{}
	state.refreshLists(context.Background())
	if pool.preferred != pool.listed[0] {
		t.Fatal("lost working proxy after refresh")
	}
	server.Close()
	pool.refresh = time.Time{}
	state.refreshLists(context.Background())
	if !pool.listFailed || len(pool.listed) != 1 {
		t.Fatal("expected previous list on failure")
	}
}

func TestFailedProxyPreference(t *testing.T) {
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer bad.Close()
	client, err := feedClient(publicClient, bad.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	pool := client.Transport.(*feedProxies)
	pool.preferred = pool.fixed[0]
	_, err = client.Get("https://1.1.1.1/feed")
	if err == nil || !strings.Contains(err.Error(), "попыток: 1") || pool.preferred != nil {
		t.Fatalf("expected failed attempt and cleared preference, got %v", err)
	}
}
