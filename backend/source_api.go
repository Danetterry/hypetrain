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
	var resultErr error
	defer func() { feedJournal.record("catalog", &Source{Kind: "hub"}, "", 0, resultErr, false) }()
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
	const maxCatalog = 16 << 20
	data, _, _, err := downloadLimited(ctx, client, strings.TrimRight(hub, "/")+"/api/namespace", maxCatalog+1)
	if err != nil || len(data) > maxCatalog || json.Unmarshal(data, &catalog) != nil || len(catalog) == 0 {
		resultErr = err
		if err == nil {
			resultErr = problem("parse", "RSSHub не вернул каталог маршрутов.", nil)
		}
		http.Error(w, "Каталог RSSHub недоступен. "+safeSourceMessage(resultErr)+" Можно ввести маршрут вручную.", http.StatusBadGateway)
		return
	}
	reply(w, catalog, nil)
}

func bridgeCatalog(w http.ResponseWriter, r *http.Request) {
	var resultErr error
	defer func() { feedJournal.record("catalog", &Source{Kind: "bridge"}, "", 0, resultErr, false) }()
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	data, _, _, err := downloadSource(ctx, client, bridgeBase()+"/?action=list")
	var list struct {
		Bridges map[string]json.RawMessage `json:"bridges"`
	}
	if err != nil || json.Unmarshal(data, &list) != nil || len(list.Bridges) == 0 {
		resultErr = err
		if err == nil {
			resultErr = problem("parse", "RSS-Bridge не вернул каталог адаптеров.", nil)
		}
		http.Error(w, "Каталог RSS-Bridge недоступен. "+safeSourceMessage(resultErr), http.StatusBadGateway)
		return
	}
	reply(w, list.Bridges, nil)
}

func previewSource(w http.ResponseWriter, r *http.Request, hub string) {
	var s Source
	var resultErr error
	warning := false
	defer func() { feedJournal.record("preview", &s, "", 0, resultErr, warning) }()
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768)).Decode(&s) != nil {
		resultErr = invalidSource(nil)
		http.Error(w, safeSourceMessage(resultErr), 400)
		return
	}
	if err := s.validate(); err != nil {
		resultErr = invalidSource(err)
		http.Error(w, safeSourceMessage(resultErr), 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 23*time.Second)
	defer cancel()
	result, err := s.read(ctx, hub)
	if err != nil {
		resultErr = err
		http.Error(w, safeSourceMessage(err), 422)
		return
	}
	count := len(result.Items)
	result.Items = result.Items[:min(count, 5)]
	for i := range result.Items {
		it := &result.Items[i]
		if i == 0 && s.Full {
			if err := s.enrich(ctx, it); err != nil {
				result.Warning = strings.TrimSpace(result.Warning + " " + fmt.Sprintf("Не удалось извлечь текст первой статьи со страницы (%s). Сохранится содержимое из фида.", safeSourceMessage(err)))
			}
		}
		it.ContentText = truncate(it.Text(), 350)
		it.ContentHTML = ""
	}
	warning = result.Warning != ""
	reply(w, struct {
		sourceResult
		Count int `json:"count"`
	}{result, count}, nil)
}
