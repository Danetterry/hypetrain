package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"time"
)

type progress struct {
	Stage  string `json:"stage"`
	Done   int64  `json:"done"`
	Total  int64  `json:"total"`
	Unit   string `json:"unit"`
	Detail string `json:"detail"`
}

func (p *Pipeline) stage(name string, n, total int, unit string) {
	p.work.Store(progress{name, int64(n), int64(total), unit, ""})
}

// Coalesce a burst of ratings into a single follow-up pass. Full runs take precedence.
func (p *Pipeline) enqueue(full, geometry bool) {
	p.queue.Lock()
	p.full = p.full || full
	p.geometry = p.geometry || geometry
	p.pending.Store(true)
	if !p.running.Swap(true) {
		go p.drain()
	}
	p.queue.Unlock()
}
func (p *Pipeline) Run(_ context.Context)     { p.enqueue(true, true) }
func (p *Pipeline) Rescore(_ context.Context) { p.enqueue(false, false) }
func (p *Pipeline) drain() {
	for {
		p.queue.Lock()
		if !p.pending.Load() {
			p.running.Store(false)
			p.queue.Unlock()
			return
		}
		p.queue.Unlock()
		p.stage("В очереди", 0, 0, "")
		time.Sleep(250 * time.Millisecond)
		p.queue.Lock()
		full, geom := p.full, p.geometry
		p.full, p.geometry = false, false
		p.pending.Store(false)
		p.queue.Unlock()
		p.jobError.Store("")
		p.processing.Lock()
		ctx := context.Background()
		if full {
			p.runOnce(ctx)
		} else {
			cfg, err := loadConfig(ctx, p.db)
			if err == nil {
				_, err = p.score(ctx, cfg, geom)
			}
			if err != nil {
				p.jobError.Store(err.Error())
				log.Print("rescore: ", err)
			}
		}
		p.processing.Unlock()
		p.stage("Готово", 1, 1, "")
	}
}

func (p *Pipeline) download(cfg Config) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	defer cancel()
	b, _ := json.Marshal(map[string]any{"model": cfg.EmbedModel, "stream": true})
	req, err := http.NewRequestWithContext(ctx, "POST", cfg.OllamaURL+"/api/pull", bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := pullClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 400))
		return fmt.Errorf("Ollama %s: %s", resp.Status, msg)
	}
	dec := json.NewDecoder(resp.Body)
	for {
		var event struct {
			Status, Error, Digest string
			Completed, Total      int64
		}
		if err = dec.Decode(&event); err != nil {
			return fmt.Errorf("загрузка прервана: %w", err)
		}
		if event.Error != "" {
			return fmt.Errorf("Ollama: %s", event.Error)
		}
		if event.Status == "success" {
			return nil
		}
		stage := "Получение модели"
		if event.Total > 0 {
			stage = "Скачивание слоя"
		}
		p.downloadState.Store(progress{stage, event.Completed, event.Total, "байт", event.Status})
	}
}

func (p *Pipeline) status() map[string]any {
	return map[string]any{"running": p.running.Load(), "queued": p.pending.Load(), "pulling": p.pulling.Load(),
		"download": p.downloadState.Load(), "work": p.work.Load(), "error": p.jobError.Load(), "pull_error": p.pullError.Load()}
}
