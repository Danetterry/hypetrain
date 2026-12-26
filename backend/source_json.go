package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Dotted names traverse objects and arrays, e.g. data.items and authors.0.name.
// No expressions or scripts from a feed are evaluated.
func atPath(value any, path string) any {
	if path == "" {
		return value
	}
	for _, part := range strings.Split(path, ".") {
		switch node := value.(type) {
		case map[string]any:
			value = node[part]
		case []any:
			i, err := strconv.Atoi(part)
			if err != nil || i < 0 || i >= len(node) {
				return nil
			}
			value = node[i]
		default:
			return nil
		}
	}
	return value
}
func stringField(obj any, path string) string {
	if path == "" {
		return ""
	}
	switch v := atPath(obj, path).(type) {
	case string:
		return strings.TrimSpace(v)
	case json.Number:
		return v.String()
	}
	return ""
}

func sourceDate(raw string) string {
	for _, layout := range []string{time.RFC3339, time.DateTime, time.DateOnly, "02.01.2006 15:04", "02.01.2006", time.RFC1123Z} {
		if t, e := time.Parse(layout, raw); e == nil {
			return t.Format(time.RFC3339)
		}
	}
	if n, e := strconv.ParseInt(raw, 10, 64); e == nil && (len(raw) == 10 || len(raw) == 13) {
		if len(raw) == 13 {
			n /= 1000
		}
		return time.Unix(n, 0).UTC().Format(time.RFC3339)
	}
	return ""
}

func readJSONList(data []byte, base *url.URL, s Source) (sourceResult, error) {
	var obj any
	var result sourceResult
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if decoder.Decode(&obj) != nil {
		return result, errors.New("источник не вернул JSON")
	}
	rows, ok := atPath(obj, s.Row).([]any)
	if !ok {
		return result, errors.New("по указанному пути нет массива публикаций")
	}
	for _, row := range rows[:min(len(rows), 2000)] {
		link := absolute(base, stringField(row, s.Link))
		title := stringField(row, s.Headline)
		if link == "" || title == "" {
			continue
		}
		text := stringField(row, s.Summary)
		if tagRe.MatchString(text) {
			text = stripHTML(text)
		}
		it := Item{ID: link, URL: link, Title: title, ContentText: text, DatePublished: sourceDate(stringField(row, s.Date))}
		setAuthor(&it, stringField(row, s.Author))
		result.Items = append(result.Items, it)
	}
	if len(result.Items) == 0 {
		return result, fmt.Errorf("найдено записей: %d. Проверьте пути к заголовку и ссылке", len(rows))
	}
	return result, nil
}
