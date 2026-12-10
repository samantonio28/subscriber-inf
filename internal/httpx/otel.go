package httpx

import (
	"net/http"

	"github.com/gorilla/mux"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
)

// OTelMiddleware оборачивает обработчик в серверный спан:
// извлекает W3C traceparent из входящих заголовков (от gateway или другого
// сервиса) и создаёт спан на весь запрос. Регистрируется после metrics
// и read-only, но перед access-log — чтобы логи видели trace_id.
func OTelMiddleware(operation string) mux.MiddlewareFunc {
	return func(next http.Handler) http.Handler {
		return otelhttp.NewHandler(next, operation)
	}
}
