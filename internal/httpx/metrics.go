package httpx

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/mux"
	"go.opentelemetry.io/otel/trace"
)

// metricsMiddleware собирает метрики Prometheus по каждому запросу
// и проставляет X-Backend с именем экземпляра.
// Регистрируется первым (наружным), чтобы считать все запросы.
func metricsMiddleware(instance string) mux.MiddlewareFunc {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Backend", instance)
			start := time.Now()
			rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(rec, r)

			route := routeLabel(r)
			httpRequestsTotal.WithLabelValues(r.Method, route, instance).Inc()
			httpRequestDuration.WithLabelValues(r.Method, route, instance).Observe(time.Since(start).Seconds())
		})
	}
}

// routeLabel даёт стабильную низкокардинальную метку маршрута:
// /internal/users, /api/v2/subscriptions и т.д. Динамические сегменты ({id})
// не попадают в метку, чтобы не плодить временные ряды.
func routeLabel(r *http.Request) string {
	p := r.URL.Path
	parts := strings.Split(strings.Trim(p, "/"), "/")
	if len(parts) >= 2 {
		return "/" + strings.Join(parts[:2], "/")
	}
	return p
}

// TraceIDFromContext возвращает trace_id текущего спана (или пустую строку).
func TraceIDFromContext(ctx context.Context) string {
	sc := trace.SpanContextFromContext(ctx)
	if sc.HasTraceID() {
		return sc.TraceID().String()
	}
	return ""
}
