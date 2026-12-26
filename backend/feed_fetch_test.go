package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const twitterFixture = `{"version":"https://jsonfeed.org/version/1.1","title":"OpenAI","items":[{"id":"abc","url":"https://x.com/OpenAI/status/1","content_text":"test"}]}`

func mockAdapter(t *testing.T, transport archiveTransport) {
	t.Helper()
	old := client
	t.Cleanup(func() { client = old })
	client = &http.Client{Transport: transport}
}

func fixtureResponse(r *http.Request, status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Request: r, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
}

func TestTwitterXrayPreviewAndRefresh(t *testing.T) {
	calls := 0
	mockAdapter(t, func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.String() != "http://rsshub-xray:1200/twitter/user/OpenAI?format=json" {
			t.Fatal(r.URL)
		}
		if calls%2 == 1 {
			return fixtureResponse(r, 503, "internal detail"), nil
		}
		return fixtureResponse(r, 200, twitterFixture), nil
	})
	w := httptest.NewRecorder()
	previewSource(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"kind":"hub","url":"/twitter/user/OpenAI","proxy":"xray"}`)), "http://rsshub:1200")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"count":1`) || calls != 2 {
		t.Fatal(w.Code, w.Body, calls)
	}
	source := Source{Kind: "hub", URL: "/twitter/user/OpenAI", Proxy: "xray"}
	result, _, err := readFeed(t.Context(), "http://rsshub:1200", "", &source)
	if err != nil || len(result.Items) != 1 || calls != 4 {
		t.Fatal(result, err, calls)
	}
}

func TestMissingAdapterDNS(t *testing.T) {
	old := activeProxy.Load()
	t.Cleanup(func() { activeProxy.Store(old) })
	activeProxy.Store(&proxyState{config: proxyConfig{Mode: "direct", Fixed: "http://proxy.invalid:80"}, client: publicClient})
	calls := 0
	mockAdapter(t, func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Host != "rsshub-proxy:1200" {
			t.Fatal(r.URL)
		}
		return nil, &net.DNSError{Err: "no such host", Name: "rsshub-proxy", Server: "127.0.0.11:53", IsNotFound: true}
	})
	w := httptest.NewRecorder()
	previewSource(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"kind":"hub","url":"/twitter/user/OpenAI?private=value","proxy":"proxy"}`)), "")
	msg := w.Body.String()
	if calls != 1 || w.Code != 422 || !strings.Contains(msg, "docker compose up -d rsshub-proxy") || strings.Contains(msg, "private") || strings.Contains(msg, "127.0.0.11") {
		t.Fatal(w.Code, msg, calls)
	}
	err := (Source{Kind: "bridge", Proxy: "tor"}).feedError("http://rss-bridge-tor/", &net.DNSError{IsNotFound: true})
	if !strings.Contains(err.Error(), "--profile feed-tor") {
		t.Fatal(err)
	}
}

func TestRedditBridgeRetry(t *testing.T) {
	calls := 0
	mockAdapter(t, func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Host != "rss-bridge-xray" || r.URL.Query().Get("r") != "GoLang" || r.URL.Query().Get("d") != "hot" {
			t.Fatal(r.URL)
		}
		if calls == 1 {
			return fixtureResponse(r, 502, ""), nil
		}
		return fixtureResponse(r, 200, `<feed xmlns="http://www.w3.org/2005/Atom"><title>Reddit</title><entry><title>Post</title><id>abc</id></entry></feed>`), nil
	})
	s := Source{Kind: "bridge", Bridge: "RedditBridge", Proxy: "xray", Params: map[string]string{"r": "/r/GoLang/", "d": "Hot"}}
	result, _, err := readFeed(t.Context(), "", "", &s)
	if err != nil || calls != 2 || len(result.Items) != 1 || result.Warning != "" {
		t.Fatal(result, calls, err)
	}
}

func TestLegacyRSSHubRetryAndRedaction(t *testing.T) {
	calls := 0
	mockAdapter(t, func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Query().Get("format") != "json" || len(r.URL.Query()["format"]) != 1 {
			t.Fatal(r.URL)
		}
		return fixtureResponse(r, 503, "secret-body"), nil
	})
	_, _, err := readFeed(t.Context(), "http://rsshub:1200", "/twitter/user/OpenAI?format=xml&secret-query=x", nil)
	if err == nil || calls != 2 || !strings.Contains(err.Error(), "HTTP 503") || strings.Contains(err.Error(), "secret") {
		t.Fatal(err, calls)
	}
}

func TestNoRetryOrRedirectOutsideAdapter(t *testing.T) {
	for _, status := range []int{302, 401, 403, 404, 429, 503} {
		calls := 0
		c := &http.Client{Transport: archiveTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.URL.Host != "rsshub-xray:1200" {
				t.Fatal("route changed")
			}
			resp := fixtureResponse(r, status, "")
			if status == 302 {
				resp.Header.Set("Location", "https://example.org")
			}
			if status == 503 {
				resp.Header.Set("Retry-After", "60")
			}
			return resp, nil
		})}
		_, err := (Source{Kind: "hub", Proxy: "xray"}).fetchFeed(t.Context(), c, "http://rsshub-xray:1200/test")
		if err == nil || calls != 1 {
			t.Fatal(status, err, calls)
		}
	}
}

func TestFeedRetryBudget(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	calls := 0
	c := &http.Client{Transport: archiveTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		return fixtureResponse(r, 503, ""), nil
	})}
	_, err := (Source{}).fetchFeed(ctx, c, "https://example.org")
	if err == nil || calls != 1 {
		t.Fatal(err, calls)
	}
	cancel()
	_, err = (Source{}).fetchFeed(ctx, c, "https://example.org")
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestAdapterDNSBeforeOptionalProfiles(t *testing.T) {
	for _, service := range []string{"rsshub-xray", "rss-bridge-xray", "rsshub-proxy", "rss-bridge-proxy"} {
		mode, ok := resolveAdapter(t.Context(), "172.19.0.8:4532", func(ctx context.Context, network, name string) ([]net.IP, error) {
			if _, bounded := ctx.Deadline(); !bounded || strings.HasSuffix(name, "-direct") || strings.HasSuffix(name, "-tor") {
				t.Error(name)
			}
			if name == service {
				return []net.IP{net.ParseIP("172.19.0.8")}, nil
			}
			return nil, &net.DNSError{IsNotFound: true}
		})
		if !ok || !strings.HasSuffix(service, "-"+mode) {
			t.Fatal(service, mode, ok)
		}
	}
}

// Emulate Xray locally. The SOCKS server consumes the requested IP itself,
// without dialing a destination or needing a real Xray configuration.
func TestXraySOCKSFeedRetry(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	t.Setenv("XRAY_ADDRESS", listener.Addr().String())
	done := make(chan error, 1)
	serve := func(status int) error {
		conn, err := listener.Accept()
		if err != nil {
			return err
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(3 * time.Second))
		var buf [10]byte
		if _, err = io.ReadFull(conn, buf[:3]); err != nil {
			return err
		}
		if _, err = conn.Write([]byte{5, 0}); err != nil {
			return err
		}
		if _, err = io.ReadFull(conn, buf[:]); err != nil {
			return err
		}
		if buf != [10]byte{5, 1, 0, 1, 1, 1, 1, 1, 0, 80} {
			return fmt.Errorf("unexpected CONNECT %v", buf)
		}
		if _, err = conn.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0}); err != nil {
			return err
		}
		if _, err = http.ReadRequest(bufio.NewReader(conn)); err != nil {
			return err
		}
		_, err = fmt.Fprintf(conn, "HTTP/1.1 %d %s\r\nConnection: close\r\nContent-Length: %d\r\n\r\n%s", status, http.StatusText(status), len(twitterFixture), twitterFixture)
		return err
	}
	go func() {
		if err := serve(503); err != nil {
			done <- err
			return
		}
		done <- serve(200)
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	result, err := (Source{Kind: "feed", Proxy: "xray", URL: "http://1.1.1.1/feed", Limit: 1}).read(ctx, "")
	if err != nil || len(result.Items) != 1 {
		t.Fatal(result, err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestAdapterDNSStalledPeer(t *testing.T) {
	for _, tc := range []struct{ unavailable, service, mode string }{
		{"rsshub", "rss-bridge-xray", "xray"},
		{"rsshub-direct", "rsshub-tor", "tor"},
	} {
		ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
		mode, ok := resolveAdapter(ctx, "172.20.0.3:61000", func(ctx context.Context, network, name string) ([]net.IP, error) {
			switch name {
			case tc.unavailable:
				<-ctx.Done()
				return nil, ctx.Err()
			case tc.service:
				return []net.IP{net.ParseIP("172.20.0.3")}, nil
			default:
				return nil, &net.DNSError{IsNotFound: true}
			}
		})
		cancel()
		if !ok || mode != tc.mode {
			t.Errorf("%s prevented resolving %s", tc.unavailable, tc.service)
		}
	}
}

func TestBridgeEmbedded503Retry(t *testing.T) {
	for _, firstStatus := range []int{200, 502} {
		calls := 0
		mockAdapter(t, func(r *http.Request) (*http.Response, error) {
			if r.URL.Host != "rss-bridge-xray" {
				t.Fatal(r.URL)
			}
			calls++
			status := 200
			body := "Bridge returned error 503! (20800)"
			if calls == 1 {
				status = firstStatus
			}
			if calls == 2 && firstStatus == 200 {
				body = "Recovered"
			}
			return fixtureResponse(r, status, `<feed xmlns="http://www.w3.org/2005/Atom"><title>Test</title><entry><id>x</id><title>`+body+`</title></entry></feed>`), nil
		})
		s := Source{Kind: "bridge", Bridge: "TestBridge", Proxy: "xray"}
		result, _, err := readFeed(t.Context(), "", "", &s)
		if calls != 2 {
			t.Errorf("got %d attempts", calls)
		}
		if firstStatus == 200 && (err != nil || len(result.Items) != 1 || result.Items[0].Title != "Recovered") {
			t.Errorf("did not recover: %v", err)
		}
		if firstStatus == 502 && (err == nil || !strings.Contains(err.Error(), "503")) {
			t.Errorf("expected final 503, got %v", err)
		}
	}
}
