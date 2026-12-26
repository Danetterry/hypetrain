package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Keep route templates and examples, not the full RSSHub documentation.
func hubCatalog(w http.ResponseWriter, r *http.Request, hub string) {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	var catalog map[string]struct {
		Name   string `json:"name"`
		URL    string `json:"url"`
		Routes map[string]struct {
			Name    string `json:"name"`
			Example string `json:"example"`
		} `json:"routes"`
	}
	if err := doJSON(ctx, client, http.MethodGet, strings.TrimRight(hub, "/")+"/api/namespace", nil, &catalog); err != nil || len(catalog) == 0 {
		http.Error(w, "Каталог RSSHub недоступен. Можно ввести маршрут вручную.", http.StatusBadGateway)
		return
	}
	reply(w, catalog, nil)
}

func bridgeCatalog(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	data, _, _, err := downloadSource(ctx, client, bridgeBase()+"/?action=list")
	var list struct {
		Bridges map[string]json.RawMessage `json:"bridges"`
	}
	if err != nil || json.Unmarshal(data, &list) != nil || len(list.Bridges) == 0 {
		http.Error(w, "RSS-Bridge недоступен. Проверьте запуск сервиса rss-bridge или выберите другой способ.", http.StatusBadGateway)
		return
	}
	reply(w, list.Bridges, nil)
}

func previewSource(w http.ResponseWriter, r *http.Request, hub string) {
	var s Source
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768)).Decode(&s) != nil {
		http.Error(w, "проверьте параметры источника", 400)
		return
	}
	if err := s.validate(); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 23*time.Second)
	defer cancel()
	result, err := s.read(ctx, hub)
	if err != nil {
		http.Error(w, err.Error(), 422)
		return
	}
	count := len(result.Items)
	result.Items = result.Items[:min(count, 5)]
	for i := range result.Items {
		it := &result.Items[i]
		if i == 0 && s.Full {
			if err := s.enrich(ctx, it); err != nil {
				result.Warning = strings.TrimSpace(result.Warning + " " + fmt.Sprintf("Не удалось извлечь текст первой статьи со страницы (%v). Сохранится содержимое из фида.", err))
			}
		}
		it.ContentText = truncate(it.Text(), 350)
		it.ContentHTML = ""
	}
	reply(w, struct {
		sourceResult
		Count int `json:"count"`
	}{result, count}, nil)
}
