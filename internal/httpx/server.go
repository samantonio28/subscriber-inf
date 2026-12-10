// Package httpx — общая обвязка HTTP-сервера для всех сервисов:
// метрики Prometheus, health/readiness, CORS, access-лог с trace_id,
// READ_ONLY-режим и интеграция OpenTelemetry.
package httpx

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/gorilla/mux"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

var (
	httpRequestsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "http_requests_total",
			Help: "Количество HTTP-запросов по методу, маршруту и экземпляру.",
		},
		[]string{"method", "route", "instance"},
	)
	httpRequestDuration = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "http_request_duration_seconds",
			Help:    "Длительность обработки HTTP-запросов по методу, маршруту и экземпляру.",
			Buckets: prometheus.DefBuckets,
		},
		[]string{"method", "route", "instance"},
	)
)

func init() {
	prometheus.MustRegister(httpRequestsTotal, httpRequestDuration)
}

// Options — параметры сборки роутера сервиса.
type Options struct {
	Instance string // имя экземпляра (label instance, заголовок X-Backend)
	ReadOnly bool   // блокировать изменяющие запросы (403)

	// Ready проверяет готовность обслуживать запросы (зависимости).
	// Возвращает nil либо ошибку с описанием недоступной зависимости.
	Ready func(ctx context.Context) error
}

// statusRecorder запоминает код ответа для метрик.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

// NewRouter собирает mux.Router со стандартным набором middleware:
// metrics (наружный) → read-only → otel (если включён) → access-log.
func NewRouter(o Options, middlewares ...mux.MiddlewareFunc) *mux.Router {
	r := mux.NewRouter()
	r.Use(metricsMiddleware(o.Instance))
	if o.ReadOnly {
		r.Use(readOnlyMiddleware())
	}
	for _, m := range middlewares {
		r.Use(m)
	}

	// /health — liveness: процесс жив.
	r.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}).Methods(http.MethodGet)

	// /ready — readiness: зависимости доступны.
	r.HandleFunc("/ready", func(w http.ResponseWriter, req *http.Request) {
		ctx, cancel := context.WithTimeout(req.Context(), 2*time.Second)
		defer cancel()
		if o.Ready != nil {
			if err := o.Ready(ctx); err != nil {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusServiceUnavailable)
				_ = json.NewEncoder(w).Encode(map[string]string{"status": "not_ready", "reason": err.Error()})
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ready"}`))
	}).Methods(http.MethodGet)

	// /metrics — скрейп Prometheus.
	r.Handle("/metrics", promhttp.Handler()).Methods(http.MethodGet)

	return r
}

func readOnlyMiddleware() mux.MiddlewareFunc {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case http.MethodGet, http.MethodHead, http.MethodOptions:
				next.ServeHTTP(w, r)
			default:
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"message":"read-only instance: write operations are not allowed"}`))
			}
		})
	}
}
