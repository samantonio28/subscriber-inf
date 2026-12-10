// Package gateway — BFF-шлюз: единственная точка входа внешнего API.
// Реализует контракты v2 (openapi.yaml) и v1 (doc.yaml), вызывая
// доменные сервисы по HTTP. Данные не хранит.
package gateway

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/samantonio28/subscriber-inf/internal/svcclient"
)

// Gateway — набор клиентов доменных сервисов.
// Адреса зависят от режима экземпляра (write/read/mirror) — их задаёт compose.
type Gateway struct {
	Users   svcclient.Doer
	Catalog svcclient.Doer
	Subs    svcclient.Doer
	Stats   svcclient.Doer
}

func New(usersURL, catalogURL, subsURL, statsURL string) *Gateway {
	return NewWithClients(
		svcclient.New(usersURL), svcclient.New(catalogURL),
		svcclient.New(subsURL), svcclient.New(statsURL),
	)
}

func NewWithClients(users, catalog, subs, stats svcclient.Doer) *Gateway {
	return &Gateway{Users: users, Catalog: catalog, Subs: subs, Stats: stats}
}

// V1 — обёртка для реализации legacy-интерфейса (api.ServerInterface).
// Отдельный тип нужен, чтобы методы v1/v2 не конфликтовали на одном ресивере.
func NewV1(g *Gateway) *V1 { return &V1{gw: g} }

// V1 — реализация api.ServerInterface (legacy /api/v1).
type V1 struct {
	gw *Gateway
}

// ---------- конвертация дат: внешние MM-YYYY ↔ внутренние 2006-01-02 ----------

func monthToInternal(s string) (string, error) {
	t, err := time.Parse("01-2006", s)
	if err != nil {
		return "", fmt.Errorf("invalid month %q (expected MM-YYYY): %w", s, err)
	}
	return t.Format("2006-01-02"), nil
}

func monthFromInternal(s string) string {
	if s == "" {
		return ""
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return s
	}
	return t.Format("01-2006")
}

func ptr[T any](v T) *T { return &v }

// ---------- helpers ----------

func respondJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func respondErr(w http.ResponseWriter, status int, msg string) {
	respondJSON(w, status, map[string]string{"message": msg})
}

// mapSvcErr — единая трансляция ошибок svcclient в HTTP-ответ gateway.
func mapSvcErr(w http.ResponseWriter, err error) {
	var svcErr *svcclient.Error
	if asSvcErr(err, &svcErr) {
		respondErr(w, svcErr.Status, svcErr.Message)
		return
	}
	// Сетевая недоступность сервиса (после ретраев клиента).
	respondErr(w, http.StatusServiceUnavailable, "service unavailable: "+err.Error())
}

func asSvcErr(err error, target **svcclient.Error) bool {
	e, ok := err.(*svcclient.Error)
	if ok {
		*target = e
	}
	return ok
}
