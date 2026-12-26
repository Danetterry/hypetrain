package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestXraySettings(t *testing.T) {
	previous := activeProxy.Swap(&proxyState{config: proxyConfig{Mode: "direct"}, client: publicClient})
	defer activeProxy.Store(previous)
	dir := t.TempDir()
	t.Setenv("XRAY_CONFIG_DIR", dir)
	t.Setenv("XRAY_ADDRESS", "xray:1080")
	t.Setenv("TOR_CONFIG_DIR", "")
	db := &proxyDB{}
	file := filepath.Join(dir, "config.json")
	put := func(raw, result string, code int) {
		t.Helper()
		body, _ := json.Marshal(proxyUpdate{Mode: "xray", Xray: &raw})
		if result != "" {
			cfg, err := xrayJSON(raw)
			if err != nil {
				t.Fatal(err)
			}
			// Simulate the sidecar acknowledging only the published version.
			go func() {
				for {
					select {
					case <-t.Context().Done():
						return
					case <-time.After(10 * time.Millisecond):
						if b, err := os.ReadFile(file); err == nil && string(b) == cfg {
							status := fmt.Sprintf("%x %s\n", sha256.Sum256(b), result)
							_ = os.WriteFile(filepath.Join(dir, "status"), []byte(status), 0600)
							return
						}
					}
				}
			}()
		}
		w := httptest.NewRecorder()
		saveProxy(db, w, httptest.NewRequest("PUT", "/api/proxy", bytes.NewReader(body)))
		if w.Code != code || strings.Contains(w.Body.String(), "secret") {
			t.Fatalf("unexpected response, status %d", w.Code)
		}
	}
	for _, invalid := range []string{"{", "null", `{"outbounds":[]}`, `{"outbounds":[{}]}`} {
		put(invalid, "", 400)
	}
	raw := `{"inbounds":[{"port":9999}],"log":{"access":"file"},"api":{},"outbounds":[{"protocol":"wireguard","settings":{"secretKey":"secret","noKernelTun":true}}]}`
	put(raw, "ok", 200)
	saved := db.saved.Xray
	if !strings.Contains(saved, "secret") || !strings.Contains(saved, `"port":1080`) || strings.Contains(saved, "9999") || strings.Contains(saved, "access") || currentProxy().status()["has_xray"] != true {
		t.Fatal("incorrect managed config")
	}
	put(`{"outbounds":[{"protocol":"unknown"}]}`, "error", 400)
	db.fail = true
	put(`{"outbounds":[{"protocol":"freedom"}]}`, "ok", 500)
	if b, err := os.ReadFile(file); err != nil || string(b) != saved || currentProxy().config.Xray != saved {
		t.Fatal("previous Xray configuration was not restored")
	}
	db.fail = false
	put("", "", 200)
	if _, err := os.Stat(file); !os.IsNotExist(err) || db.saved.Xray != "" {
		t.Fatal("config not cleared")
	}
	t.Setenv("XRAY_ADDRESS", "external:1080")
	put(raw, "", 400)
}
