package main

import (
	"encoding/json"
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
