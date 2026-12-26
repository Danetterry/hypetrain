package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

type proxyDB struct {
	saved proxyConfig
	fail  bool
}

func (db *proxyDB) Exec(ctx context.Context, q string, args ...any) (pgconn.CommandTag, error) {
	if db.fail {
		return pgconn.CommandTag{}, errors.New("db error")
	}
	db.saved = args[0].(proxyConfig)
	return pgconn.CommandTag{}, nil
}

func TestProxySettings(t *testing.T) {
	previous := activeProxy.Load()
	defer activeProxy.Store(previous)
	dir := t.TempDir()
	t.Setenv("TOR_CONFIG_DIR", dir)
	t.Setenv("TOR_ADDRESS", "tor:9050")
	db := &proxyDB{}
	put := func(data string, code int) {
		t.Helper()
		w := httptest.NewRecorder()
		saveProxy(db, w, httptest.NewRequest("PUT", "/api/proxy", strings.NewReader(data)))
		if w.Code != code {
			t.Fatalf("unexpected %d: %s", w.Code, w.Body)
		}
		if strings.Contains(w.Body.String(), "secret") || strings.Contains(w.Body.String(), "192.0.2.1") {
			t.Fatal("secret in response")
		}
	}
	put(`{"mode":"proxy"}`, 400)
	put(`{"mode":"proxy","fixed":"socks5://user:secret@private.example:1080"}`, 200)
	if currentProxy().status()["mode"] != "socks5" {
		t.Fatal("missing proxy")
	}
	for _, line := range []string{"obfs4 bad", "SocksPort 8080", "Bridge obfs4 127.0.0.1:443"} {
		body, _ := json.Marshal(proxyConfig{Mode: "tor", Bridges: line})
		put(string(body), 400)
	}
	if currentProxy().status()["mode"] != "socks5" {
		t.Fatal("invalid update changed route")
	}
	bridge := "obfs4 192.0.2.1:443 " + strings.Repeat("A", 40) + " cert=" + strings.Repeat("b", 70) + " iat-mode=0"
	put(`{"mode":"tor","bridges":"Bridge `+bridge+`"}`, 200)
	if db.saved.Fixed == "" || currentProxy().status()["mode"] != "tor" {
		t.Fatal("missing stored credentials or route")
	}
	path := filepath.Join(dir, "bridges.conf")
	db.fail = true
	put(`{"mode":"direct"}`, 500)
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "UseBridges 1\nBridge "+bridge+"\n" || currentProxy().status()["mode"] != "tor" {
		t.Fatal("rollback failed")
	}
	db.fail = false
	put(`{"mode":"tor","bridges":""}`, 200)
	if data, err := os.ReadFile(path); err != nil || string(data) != "UseBridges 0\n" {
		t.Fatal("bridge not cleared")
	}
	put(`{"mode":"direct"}`, 200)
	if _, err := os.Stat(path); !os.IsNotExist(err) || currentProxy().client != publicClient {
		t.Fatal("Tor still active")
	}
	put(`{"mode":"proxy"}`, 200)
	if currentProxy().status()["mode"] != "socks5" {
		t.Fatal("saved proxy not restored")
	}
}

func TestAdapterRestrictions(t *testing.T) {
	r := httptest.NewRequest("CONNECT", "example.org:443", nil)
	w := httptest.NewRecorder()
	adapterProxy(w, r)
	if w.Code != 403 {
		t.Fatal("non-adapter client allowed")
	}
	for _, address := range []string{"127.0.0.1:443", "10.0.0.1:443", "192.0.2.1:22"} {
		if c, err := adapterDial(t.Context(), publicClient, address, true); err == nil {
			c.Close()
			t.Fatal("private or non-web destination allowed")
		}
	}
}
