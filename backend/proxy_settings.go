package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Credentials and bridges are stored separately from recommendation settings.
// Never return this struct to the browser.
type proxyConfig struct {
	Mode    string `json:"mode"`
	Fixed   string `json:"fixed"`
	List    string `json:"list"`
	Xray    string `json:"xray,omitempty"`
	Bridges string `json:"bridges"`
}

type proxyUpdate struct {
	Mode    string  `json:"mode"`
	Fixed   *string `json:"fixed"`
	List    *string `json:"list"`
	Xray    *string `json:"xray"`
	Bridges *string `json:"bridges"`
}

func (c proxyConfig) updated(u proxyUpdate) proxyConfig {
	c.Mode = u.Mode
	if u.Fixed != nil {
		c.Fixed = strings.TrimSpace(*u.Fixed)
	}
	if u.List != nil {
		c.List = strings.TrimSpace(*u.List)
	}
	if u.Bridges != nil {
		c.Bridges = strings.TrimSpace(*u.Bridges)
	}
	return c
}

var obfs4Line = regexp.MustCompile(`^obfs4 (\S+) [0-9a-fA-F]{40} cert=[a-zA-Z0-9+/]{70}={0,2} iat-mode=[012]$`)

func bridgeLines(raw string) (string, error) {
	var out strings.Builder
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimPrefix(strings.Join(strings.Fields(line), " "), "Bridge ")
		if line == "" {
			continue
		}
		m := obfs4Line.FindStringSubmatch(line)
		if m == nil || proxyURL(m[1], true) == nil || strings.Contains(m[1], "/") {
			return "", errors.New("проверьте строку obfs4: адрес, отпечаток, cert и iat-mode")
		}
		out.WriteString("Bridge " + line + "\n")
	}
	return out.String(), nil
}

func (c proxyConfig) build() (*http.Client, string, error) {
	switch c.Mode {
	case "env":
		client, err := feedClient(publicClient, os.Getenv("FEED_PROXIES"), os.Getenv("FEED_PROXY_LIST"))
		return client, "", err
	case "direct":
		return publicClient, "", nil
	case "proxy":
		if c.Fixed == "" && c.List == "" {
			return nil, "", errors.New("добавьте прокси или HTTPS-адрес списка")
		}
		for _, raw := range strings.Fields(strings.ReplaceAll(c.Fixed, ",", " ")) {
			u := proxyURL(raw, false)
			if u == nil || u.Scheme == "tor" {
				return nil, "", errors.New("укажите HTTP или SOCKS5 прокси с портом")
			}
		}
		client, err := feedClient(publicClient, c.Fixed, c.List)
		return client, "", err
	case "xray":
		address := env("XRAY_ADDRESS", "127.0.0.1:1080")
		raw := "socks5://" + address
		if u := proxyURL(raw, false); u == nil || u.Host != address || strings.ContainsAny(address, ", \t\r\n") {
			return nil, "", errors.New("укажите один адрес Xray в XRAY_ADDRESS в формате хост:порт")
		}
		client, err := feedClient(publicClient, raw, "")
		return client, "", err
	case "tor":
		lines, err := bridgeLines(c.Bridges)
		if err != nil {
			return nil, "", err
		}
		if lines != "" && os.Getenv("TOR_CONFIG_DIR") == "" {
			return nil, "", errors.New("для управления мостами нужен контейнер Tor из Compose")
		}
		client, err := feedClient(publicClient, "tor://"+env("TOR_ADDRESS", "127.0.0.1:9050"), "")
		if lines != "" {
			lines = "UseBridges 1\n" + lines
		} else {
			lines = "UseBridges 0\n"
		}
		return client, lines, err
	}
	return nil, "", errors.New("выберите режим подключения")
}

// One atomic rename prevents the Tor container from reading half a bridge line.
func writeTorConfig(content string) error {
	dir := os.Getenv("TOR_CONFIG_DIR")
	if dir == "" {
		return nil
	}
	return writeProxyFile(dir, "bridges.conf", content)
}

func writeProxyFile(dir, filename, content string) error {
	name := filepath.Join(dir, filename)
	if content == "" {
		err := os.Remove(name)
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if old, err := os.ReadFile(name); err == nil && string(old) == content {
		return nil
	}
	f, err := os.CreateTemp(dir, ".proxy-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.WriteString(content); err == nil {
		err = f.Chmod(0644)
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), name)
}

type proxyState struct {
	routesMu  sync.Mutex
	routes    map[string]*http.Client
	config    proxyConfig
	client    *http.Client
	torConfig string
}

// A feed can use the saved proxy list even when the default route is direct.
func (s *proxyState) refreshLists(ctx context.Context) {
	s.routesMu.Lock()
	override := s.routes["proxy"]
	s.routesMu.Unlock()
	for _, client := range []*http.Client{s.client, override} {
		if client != nil {
			if pool, ok := client.Transport.(*feedProxies); ok && pool.list != "" {
				pool.refreshList(ctx)
			}
		}
	}
}

func (s *proxyState) status() map[string]any {
	status := feedProxyStatus(s.client)
	if s.config.Mode == "xray" {
		status["mode"] = "xray"
	}
	status["servers"], _ = s.fixedOptions()
	status["setting"] = s.config.Mode
	status["has_fixed"] = s.config.Fixed != ""
	status["has_list"] = s.config.List != ""
	status["has_bridges"] = s.config.Bridges != ""
	status["managed_xray"] = xrayDir() != ""
	status["has_xray"] = s.config.Xray != ""
	status["managed_tor"] = os.Getenv("TOR_CONFIG_DIR") != ""
	status["adapters"] = os.Getenv("ADAPTER_PROXY") == "1"
	return status
}

var activeProxy atomic.Pointer[proxyState]
var proxyLock sync.Mutex

func currentProxy() *proxyState {
	if s := activeProxy.Load(); s != nil {
		return s
	}
	return &proxyState{config: proxyConfig{Mode: "env"}, client: publicClient}
}

func initProxy(ctx context.Context, db *pgxpool.Pool) error {
	c := proxyConfig{Mode: "env"}
	err := db.QueryRow(ctx, "SELECT data FROM proxy_settings WHERE id=1").Scan(&c)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	client, torConfig, err := c.build()
	if err != nil {
		return err
	}
	if dir := xrayDir(); dir != "" {
		if err := writeXrayConfig(dir, c.Xray); err != nil {
			return err
		}
	}
	if err = writeTorConfig(torConfig); err != nil {
		return err
	}
	activeProxy.Store(&proxyState{config: c, client: client, torConfig: torConfig})
	return nil
}

func saveProxy(db interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}, w http.ResponseWriter, r *http.Request) {
	var u proxyUpdate
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20))
	dec.DisallowUnknownFields()
	if dec.Decode(&u) != nil {
		http.Error(w, "проверьте параметры прокси", 400)
		return
	}
	proxyLock.Lock()
	defer proxyLock.Unlock()
	old := currentProxy()
	c := old.config.updated(u)
	dir := xrayDir()
	if u.Xray != nil {
		if dir == "" || c.Mode != "xray" {
			http.Error(w, "для настройки JSON нужен встроенный Xray", 400)
			return
		}
		c.Xray = strings.TrimSpace(*u.Xray)
		if c.Xray != "" {
			content, err := xrayJSON(c.Xray)
			if err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			c.Xray = content
		}
	}
	client, torConfig, err := c.build()
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if feedTorStarted && c.Mode != "tor" {
		cfg := c
		cfg.Mode = "tor"
		_, torConfig, err = cfg.build()
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
	}
	committed := false
	if dir != "" && c.Mode == "xray" {
		if err := writeXrayConfig(dir, c.Xray); err != nil {
			http.Error(w, "не удалось записать настройки Xray", 500)
			return
		}
		defer func() {
			if !committed {
				_ = writeXrayConfig(dir, old.config.Xray)
			}
		}()
		if c.Xray != "" || u.Xray == nil {
			if err := waitXray(r.Context(), dir, c.Xray); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
		}
	}
	if err = writeTorConfig(torConfig); err != nil {
		http.Error(w, "не удалось записать настройки Tor", 500)
		return
	}
	_, err = db.Exec(r.Context(), `INSERT INTO proxy_settings(id,data) VALUES(1,$1) ON CONFLICT(id) DO UPDATE SET data=excluded.data`, c)
	if err != nil {
		_ = writeTorConfig(old.torConfig)
		http.Error(w, "не удалось сохранить прокси", 500)
		return
	}
	committed = true
	next := &proxyState{config: c, client: client, torConfig: torConfig}
	activeProxy.Store(next)
	reply(w, next.status(), nil)
}
