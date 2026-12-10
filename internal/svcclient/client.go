// Package svcclient — HTTP-клиент для межсервисного взаимодействия:
// тайм-ауты, ограниченные повторные попытки (только идемпотентные операции),
// идемпотентность записи через Idempotency-Key и распространение
// W3C traceparent (единый trace_id через все сервисы).
package svcclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
)

const (
	defaultTimeout  = 3 * time.Second
	defaultRetries  = 2
	retryBackoff    = 100 * time.Millisecond
	IdempotencyHeader = "Idempotency-Key"
)

// Error — ошибка вызова сервиса с HTTP-статусом.
type Error struct {
	Status  int    `json:"-"`
	Message string `json:"message"`
}

func (e *Error) Error() string {
	return fmt.Sprintf("service call failed: %d %s", e.Status, e.Message)
}

// Client — клиент одного сервиса (base URL фиксирован compose-сетью).
type Client struct {
	base    string
	hc      *http.Client
	timeout time.Duration
	retries int
}

// New создаёт клиент по адресу сервиса (например, "http://catalog-svc:8101").
func New(baseURL string) *Client {
	return &Client{
		base:    baseURL,
		hc:      &http.Client{Transport: otelhttp.NewTransport(http.DefaultTransport)},
		timeout: defaultTimeout,
		retries: defaultRetries,
	}
}

// Do выполняет запрос: marshal body (может быть nil), decode ответа в out (может быть nil).
// Ретраи: GET — всегда (идемпотентен); POST/PUT — только при заданном idempotencyKey.
func (c *Client) Do(ctx context.Context, method, path string, body, out any, idempotencyKey string) error {
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return fmt.Errorf("marshal request: %w", err)
		}
	}

	var lastErr error
	attempts := 1
	if method == http.MethodGet || (idempotencyKey != "" && (method == http.MethodPost || method == http.MethodPut || method == http.MethodDelete)) {
		attempts = 1 + c.retries
	}

	for i := 0; i < attempts; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(retryBackoff):
			}
		}
		lastErr = c.once(ctx, method, path, payload, out, idempotencyKey)
		if lastErr == nil {
			return nil
		}
		// Ретраим только сетевые сбои и 5xx; 4xx — ошибки клиента, повтор бессмысленен.
		if svcErr, ok := lastErr.(*Error); ok && svcErr.Status >= 400 && svcErr.Status < 500 {
			return lastErr
		}
	}
	return lastErr
}

func (c *Client) once(ctx context.Context, method, path string, payload []byte, out any, idempotencyKey string) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, method, c.base+path, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if idempotencyKey != "" {
		req.Header.Set(IdempotencyHeader, idempotencyKey)
	}

	resp, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("call %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode >= 400 {
		var e Error
		if json.Unmarshal(data, &e) == nil && e.Message != "" {
			return &Error{Status: resp.StatusCode, Message: e.Message}
		}
		return &Error{Status: resp.StatusCode, Message: string(data)}
	}

	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
	}
	return nil
}

// Ping проверяет доступность сервиса (для readiness gateway).
func (c *Client) Ping(ctx context.Context) error {
	return c.Do(ctx, http.MethodGet, "/health", nil, nil, "")
}

// Doer — интерфейс клиента, используемый gateway (позволяет подменить
// реализацию составным клиентом с раздельными маршрутами чтения/записи).
type Doer interface {
	Do(ctx context.Context, method, path string, body, out any, idempotencyKey string) error
	Ping(ctx context.Context) error
}

// Split — составной клиент: GET уходит в read-инстансы (например, против
// реплики БД в режиме mirror), запись — в write-инстансы с правами на запись.
type Split struct {
	Read  *Client
	Write *Client
}

func (c *Split) Do(ctx context.Context, method, path string, body, out any, idempotencyKey string) error {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return c.Read.Do(ctx, method, path, body, out, idempotencyKey)
	default:
		return c.Write.Do(ctx, method, path, body, out, idempotencyKey)
	}
}

func (c *Split) Ping(ctx context.Context) error {
	return c.Read.Ping(ctx)
}
