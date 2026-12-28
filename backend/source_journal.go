package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"syscall"
	"time"
)

// sourceProblem retains the underlying cause for classification without exposing
// its URL, DNS value, response body, credential or user-provided text.
type sourceProblem struct {
	category string
	message  string // only fixed messages authored by this application
	status   int
	cause    error
}

func (e *sourceProblem) Error() string { return e.message }
func (e *sourceProblem) Unwrap() error { return e.cause }
func problem(category, message string, cause error) error {
	return &sourceProblem{category: category, message: message, cause: cause}
}
func invalidSource(err error) error {
	var p *sourceProblem
	if errors.As(err, &p) {
		return err
	}
	return problem("invalid", "Проверьте параметры источника, адрес и выбранное подключение.", err)
}

const storageFullMessage = "В MinIO не хватает места для новых статей."

type sourceDiagnosis struct {
	category string
	status   int
	message  string
	action   string
}

func diagnoseSource(err error) sourceDiagnosis {
	if err == nil {
		return sourceDiagnosis{}
	}
	kind, status := "", 0
	for e := err; e != nil; e = errors.Unwrap(e) {
		if p, ok := e.(*sourceProblem); ok && p.category != "" {
			kind, status = p.category, p.status
			break
		}
	}
	var failure *sourceHTTPError
	if errors.As(err, &failure) {
		if failure.status >= 100 && failure.status <= 599 {
			status = failure.status
		}
		if kind == "" {
			switch {
			case status == 401 || status == 403 || hubFailureKind(failure.detail) == "credentials" || hubFailureKind(failure.detail) == "access":
				kind = "auth"
			case status == 429 || hubFailureKind(failure.detail) == "limited" || failure.retryAfter != "":
				kind = "rate_limit"
			default:
				kind = "http"
			}
		}
	}
	if kind == "" {
		var dns *net.DNSError
		var network net.Error
		switch {
		case errors.As(err, &dns):
			kind = "dns"
		case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
			kind = "timeout"
		case errors.As(err, &network) && network.Timeout():
			kind = "timeout"
		case errors.Is(err, syscall.ECONNREFUSED), errors.Is(err, syscall.ECONNRESET), errors.Is(err, errProxyUnavailable):
			kind = "connect"
		default:
			var request *net.OpError
			if errors.As(err, &request) {
				kind = "connect"
			} else {
				kind = "internal"
			}
		}
	}
	if status < 100 || status > 599 {
		status = 0
	}
	d := sourceDiagnosis{category: kind, status: status}
	switch kind {
	case "storage_full":
		d.message, d.action = storageFullMessage, "Освободите место и повторите обработку."
	case "dns":
		d.message, d.action = "Не удалось разрешить имя источника или контейнера.", "Проверьте DNS и состояние выбранного адаптера в Docker Compose."
	case "connect":
		d.message, d.action = "Не удалось установить соединение.", "Проверьте доступность адаптера, сети и выбранного подключения."
	case "timeout":
		d.message, d.action = "Истекло время ожидания или запрос был отменён.", "Проверьте задержку выбранного подключения и доступность источника."
	case "auth":
		d.message, d.action = "Источник отклонил доступ или требует авторизацию.", "Проверьте разрешённые учётные данные и права доступа; автоматического обхода нет."
	case "rate_limit":
		d.message, d.action = "Источник сообщил об ограничении доступа или запросов.", "Дождитесь разрешённого повтора и проверьте лимиты провайдера."
	case "http":
		d.message, d.action = "Источник или адаптер вернул ошибку HTTP.", "Проверьте состояние адаптера, маршрут и доступность внешнего источника."
		if status == 503 {
			d.message = "Источник или адаптер временно недоступен (HTTP 503). Точная причина не подтверждена."
		}
	case "parse":
		d.message, d.action = "Полученный ответ не удалось разобрать как выбранный формат.", "Проверьте формат и параметры адаптера; сайт мог изменить ответ."
	case "empty":
		d.message, d.action = "В ответе нет подходящих публикаций.", "Проверьте параметры, фильтры и доступность новых публикаций."
	case "invalid":
		d.message, d.action = "Проверьте параметры источника.", "Убедитесь, что выбраны корректный адрес, формат и подключение."
	default:
		d.category = "internal"
		d.message, d.action = "Ошибка обработки источника.", "Проверьте журнал и состояние сервиса; точная причина не подтверждена."
	}
	if status != 0 && (status != 503 || kind != "http") {
		d.message += fmt.Sprintf(" HTTP %d.", status)
	}
	return d
}

// Only application-authored safe details or fixed diagnostic text are exposed.
// Do not return an arbitrary err.Error(), even if wrapped by another error.
func safeSourceMessage(err error) string {
	if err == nil {
		return ""
	}
	var p *sourceProblem
	if errors.As(err, &p) && p.message != "" {
		return p.message
	}
	d := diagnoseSource(err)
	return d.message + " " + d.action
}

const sourceJournalCapacity = 180

type sourceJournalEntry struct {
	ID         uint64    `json:"id"`
	Time       time.Time `json:"time"`
	Operation  string    `json:"operation"`
	Source     string    `json:"source"`
	FeedID     int       `json:"feed_id,omitempty"`
	Transport  string    `json:"transport"`
	Outcome    string    `json:"outcome"`
	Category   string    `json:"category,omitempty"`
	HTTPStatus int       `json:"http_status,omitempty"`
	Message    string    `json:"message"`
	Action     string    `json:"action,omitempty"`
}
type sourceJournal struct {
	mu      sync.Mutex
	entries [sourceJournalCapacity]sourceJournalEntry
	next    uint64
	size    int
}

var feedJournal sourceJournal

func safeSourceIdentity(s *Source, legacyRoute string) (string, string) {
	if s == nil {
		if strings.HasPrefix(legacyRoute, "/") {
			s = &Source{Kind: "hub", URL: legacyRoute}
		} else {
			return "unknown", "unknown"
		}
	}
	source := "unknown"
	switch s.Kind {
	case "hub":
		source = "rsshub"
		if strings.HasPrefix(s.URL, "/twitter/") {
			source = "rsshub/twitter"
		}
	case "bridge":
		source = "rss-bridge"
		if s.Bridge == "RedditBridge" {
			source = "rss-bridge/reddit"
		}
	case "reddit":
		source = "reddit-api"
	case "feed":
		source = "rss"
	case "auto", "html", "json":
		source = s.Kind
	}
	transport := s.Proxy
	if transport == "" {
		transport = currentProxy().config.Mode
		if transport == "" || transport == "env" {
			transport = "default"
		}
	}
	switch transport {
	case "direct", "xray", "tor", "proxy", "default":
	default:
		if strings.HasPrefix(transport, "fixed:") {
			transport = "fixed"
		} else {
			transport = "unknown"
		}
	}
	return source, transport
}
func (j *sourceJournal) record(operation string, s *Source, legacyRoute string, feedID int, err error, warning bool) {
	switch operation {
	case "preview", "add", "refresh", "catalog", "resolve":
	default:
		return
	}
	source, transport := safeSourceIdentity(s, legacyRoute)
	d := diagnoseSource(err)
	entry := sourceJournalEntry{Time: time.Now().UTC(), Operation: operation, Source: source, FeedID: max(0, feedID), Transport: transport, Outcome: "ok", Message: "Операция завершена."}
	if err != nil {
		entry.Outcome = "error"
		entry.Category = d.category
		entry.HTTPStatus = d.status
		entry.Message = d.message
		entry.Action = d.action
	} else if warning {
		entry.Message = "Операция завершена с предупреждением."
		entry.Action = "Проверьте предупреждение в карточке источника."
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.next++
	entry.ID = j.next
	j.entries[(j.next-1)%sourceJournalCapacity] = entry
	if j.size < sourceJournalCapacity {
		j.size++
	}
}
func (j *sourceJournal) snapshot() []sourceJournalEntry {
	j.mu.Lock()
	defer j.mu.Unlock()
	result := make([]sourceJournalEntry, 0, j.size)
	for i := 0; i < j.size; i++ {
		result = append(result, j.entries[(j.next-1-uint64(i))%sourceJournalCapacity])
	}
	return result
}
func sourceJournalHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	reply(w, feedJournal.snapshot(), nil)
}
