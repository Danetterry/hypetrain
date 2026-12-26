package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFeedRouteSelection(t *testing.T) {
	p := &proxyState{config: proxyConfig{Mode: "direct", Fixed: "http://user:secret@first.invalid:3128 socks5://second.invalid:1080"}, client: publicClient}
	options, _ := p.fixedOptions()
	if len(options) != 2 {
		t.Fatal(options)
	}
	data, _ := json.Marshal(p.status())
	if strings.Contains(string(data), "secret") || strings.Contains(string(data), "invalid") {
		t.Fatal("proxy credentials or host exposed")
	}
	id := options[1].ID
	c, err := p.route(id)
	if err != nil {
		t.Fatal(err)
	}
	pool := c.Transport.(*feedProxies)
	if len(pool.fixed) != 1 || pool.fixed[0].Hostname() != "second.invalid" {
		t.Fatal("incorrect server")
	}
	auto, err := p.route("proxy")
	if err != nil || len(auto.Transport.(*feedProxies).fixed) != 2 {
		t.Fatal("incorrect pool")
	}
	if again, _ := p.route("proxy"); again != auto {
		t.Fatal("proxy pool not reused")
	}
	other := &proxyState{config: proxyConfig{Mode: "proxy", Fixed: "http://first.invalid:3128"}, client: auto}
	if c, err = other.route(id); err == nil || c != nil {
		t.Fatal("removed server must fail closed")
	}
	if c, _ = other.route(""); c != auto {
		t.Fatal("default route")
	}
	if c, _ = other.route("direct"); c != publicClient {
		t.Fatal("explicit direct route")
	}
}

func TestFeedAdapterRoutes(t *testing.T) {
	for _, s := range []Source{{Kind: "hub", URL: "/news", Proxy: "direct"}, {Kind: "bridge", Bridge: "NewsBridge", Proxy: "direct"}} {
		if err := s.validate(); err != nil {
			t.Fatal(err)
		}
		address, c, err := s.endpoint("http://rsshub:1200")
		want := "http://rsshub-direct:1200/"
		if s.Kind == "bridge" {
			want = "http://rss-bridge-direct/"
		}
		if err != nil || c != client || !strings.HasPrefix(address, want) {
			t.Fatal(address, err)
		}
		s.Proxy = "direct@evil.invalid"
		if s.validate() == nil {
			t.Fatal("invalid route allowed")
		}
	}
}

func TestFeedTorWithDirectDefault(t *testing.T) {
	old, started := activeProxy.Load(), feedTorStarted
	defer func() { activeProxy.Store(old); feedTorStarted = started }()
	feedTorStarted = false
	dir := t.TempDir()
	t.Setenv("TOR_CONFIG_DIR", dir)
	p := &proxyState{config: proxyConfig{Mode: "direct", Bridges: "obfs4 192.0.2.1:443 " + strings.Repeat("a", 40) + " cert=" + strings.Repeat("b", 70) + " iat-mode=0"}, client: publicClient}
	activeProxy.Store(p)
	c, err := sourceClient("tor")
	if err != nil || feedProxyStatus(c)["mode"] != "tor" {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "bridges.conf"))
	if err != nil || !strings.HasPrefix(string(data), "UseBridges 1\n") {
		t.Fatal(err)
	}
	if currentProxy().client != publicClient {
		t.Fatal("global route changed")
	}
}

func TestXrayRoute(t *testing.T) {
	t.Setenv("XRAY_ADDRESS", "xray.internal:1080")
	cfg := proxyConfig{Mode: "xray", Fixed: "other:3128", List: "https://other.invalid/list"}
	client, bridges, err := cfg.build()
	if err != nil || bridges != "" {
		t.Fatal(err, bridges)
	}
	state := &proxyState{config: cfg, client: client}
	if state.status()["mode"] != "xray" {
		t.Fatal("missing Xray status")
	}
	for _, mode := range []string{"", "xray"} {
		if c, err := state.route(mode); err != nil || c != client {
			t.Fatal("wrong global route", err)
		}
	}
	direct := &proxyState{config: proxyConfig{Mode: "direct"}, client: publicClient}
	override, err := direct.route("xray")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []*http.Client{client, override} {
		p := c.Transport.(*feedProxies)
		if p.list != "" || len(p.fixed) != 1 || p.fixed[0].String() != "socks5://xray.internal:1080" {
			t.Fatal("expected only the Xray SOCKS5 endpoint")
		}
	}
	for _, s := range []Source{{Kind: "hub", URL: "/news", Proxy: "xray"}, {Kind: "bridge", Bridge: "NewsBridge", Proxy: "xray"}} {
		if err := s.validate(); err != nil || !strings.Contains(s.adapterBase(""), "-xray") {
			t.Fatal("wrong adapter route", err)
		}
	}
	for _, addr := range []string{"bad", "a:1080,b:1080", "user:pass@host:1080", "host:0"} {
		t.Setenv("XRAY_ADDRESS", addr)
		if _, _, err := cfg.build(); err == nil {
			t.Fatal("invalid Xray endpoint accepted")
		}
	}
}
