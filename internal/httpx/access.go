package httpx

import (
	"net/http"
	"time"

	"github.com/gorilla/mux"
	"github.com/samantonio28/subscriber-inf/internal/logger"
	"github.com/sirupsen/logrus"
)

// AccessLogMiddleware пишет JSON-лог о каждом запросе с trace_id.
// Регистрируется ВНУТРИ otel-мидлвари, чтобы видеть контекст трейсинга.
func AccessLogMiddleware(log logger.Logger) mux.MiddlewareFunc {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			next.ServeHTTP(w, r)

			// Важно: Info вызываем на logrus.Entry (с полями), а не на Logger —
			// иначе fields (включая trace_id) теряются.
			// logger.Entry — определённый тип над *logrus.Entry, поэтому явное приведение.
			entry := log.WithFields(map[string]any{
				"method":      r.Method,
				"path":        r.URL.Path,
				"remote_addr": r.RemoteAddr,
				"user_agent":  r.UserAgent(),
				"trace_id":    TraceIDFromContext(r.Context()),
				"duration":    time.Since(start).String(),
			})
			(*logrus.Entry)(entry).Info("request completed")
		})
	}
}
