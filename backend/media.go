package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

const (
	mediaLimit    = 256 << 20
	mediaBudget   = 2 << 30
	mediaLifetime = 7 * 24 * time.Hour
	typeBytes     = 128
)

type mediaCache struct {
	dir      string
	route    func(context.Context, int) (*http.Client, error)
	loads    singleflight.Group
	slots    chan struct{}
	pruneMu  sync.Mutex
	free     int64
	nextScan time.Time
}

func newMediaCache(dir string, route func(context.Context, int) (*http.Client, error)) *mediaCache {
	return &mediaCache{dir: dir, route: route, slots: make(chan struct{}, 4)}
}

func (m *mediaCache) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw := r.URL.Query().Get("url")
	u, err := url.Parse(raw)
	if err != nil || !webURL(u) || len(raw) > 8192 {
		http.Error(w, "Некорректный адрес медиа", 400)
		return
	}
	var feedID int
	if r.URL.Query().Has("feed_id") {
		feedID, err = strconv.Atoi(r.URL.Query().Get("feed_id"))
		if err != nil || feedID <= 0 {
			http.Error(w, "Некорректный фид", 400)
			return
		}
	}
	// The same URL can yield different bytes via different feed routes.
	// Scope both on-disk hits and in-flight downloads like the browser URL.
	key := strconv.Itoa(feedID) + "\x00" + raw
	name := filepath.Join(m.dir, fmt.Sprintf("%x.media", sha256.Sum256([]byte(key))))
	_, err, _ = m.loads.Do(name, func() (any, error) {
		if info, err := os.Stat(name); err == nil && time.Since(info.ModTime()) < mediaLifetime {
			return nil, nil
		}
		// A player can abandon the initial request and immediately request a byte range.
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		return nil, m.fetch(ctx, raw, name, feedID)
	})
	if err != nil {
		http.Error(w, "Не удалось загрузить медиа", 502)
		return
	}
	f, err := os.Open(name)
	if err != nil {
		http.Error(w, "Файл недоступен", 500)
		return
	}
	defer f.Close()
	var header [typeBytes]byte
	info, err := f.Stat()
	if err == nil {
		_, err = io.ReadFull(f, header[:])
	}
	if err != nil {
		http.Error(w, "Ошибка чтения медиа", 500)
		return
	}
	w.Header().Set("Content-Type", strings.TrimRight(string(header[:]), "\x00"))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	http.ServeContent(w, r, "", info.ModTime(), io.NewSectionReader(f, typeBytes, info.Size()-typeBytes))
}

func (m *mediaCache) fetch(ctx context.Context, raw, name string, feedID int) error {
	select {
	case m.slots <- struct{}{}:
		defer func() { <-m.slots }()
	case <-ctx.Done():
		return ctx.Err()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return err
	}
	base, err := m.route(ctx, feedID)
	if err != nil {
		return err
	}
	client := *base
	client.Timeout = 0 // The download context already limits the entire transfer.
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	kind, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || resp.StatusCode != 200 || resp.ContentLength > mediaLimit || len(kind) >= typeBytes ||
		!(strings.HasPrefix(kind, "image/") || strings.HasPrefix(kind, "video/") || strings.HasPrefix(kind, "audio/")) {
		return errors.New("unsupported media")
	}
	if err = os.MkdirAll(m.dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(m.dir, "partial-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	// Keep MIME and payload together so rename publishes them atomically.
	var header [typeBytes]byte
	copy(header[:], kind)
	if _, err = f.Write(header[:]); err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(resp.Body, mediaLimit+1))
	if err != nil {
		return err
	}
	if n == 0 || n > mediaLimit {
		return errors.New("invalid media size")
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), name); err != nil {
		return err
	}
	m.prune(n + typeBytes)
	return nil
}

// Track remaining space between scans so a page of small images normally
// needs only one directory walk. Serialize cleanup across concurrent downloads.
func (m *mediaCache) prune(added int64) {
	m.pruneMu.Lock()
	defer m.pruneMu.Unlock()
	m.free -= added
	if m.free >= 0 && time.Now().Before(m.nextScan) {
		return
	}
	m.nextScan = time.Now().Add(time.Hour)

	entries, _ := os.ReadDir(m.dir)
	var files []os.FileInfo
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if strings.HasPrefix(e.Name(), "partial-") && time.Since(info.ModTime()) > time.Hour {
			os.Remove(filepath.Join(m.dir, e.Name()))
		}
		if strings.HasSuffix(e.Name(), ".media") && len(e.Name()) == 70 {
			files = append(files, info)
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].ModTime().After(files[j].ModTime()) })
	var total int64
	for _, f := range files {
		if total+f.Size() > mediaBudget || time.Since(f.ModTime()) >= mediaLifetime {
			os.Remove(filepath.Join(m.dir, f.Name()))
			continue
		}
		total += f.Size()
	}
	m.free = mediaBudget - total
}
