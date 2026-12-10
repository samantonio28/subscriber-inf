// subs-svc — сервис «Подписки» (subs_db): подписки, покупки (сага), платежи.
package main

import (
	"context"
	"log"
	"os"
	"time"

	"github.com/samantonio28/subscriber-inf/internal/httpx"
	"github.com/samantonio28/subscriber-inf/internal/subsvc"
)

func main() {
	ctx := context.Background()

	deps, err := httpx.Bootstrap(ctx, "subs-svc", true)
	if err != nil {
		log.Fatal(err)
	}
	defer deps.Shutdown()

	// Адреса соседей задаются compose'ом по режиму экземпляра (write/read/mirror).
	svc := subsvc.New(
		deps.Pool,
		deps.Redis,
		httpx.EnvDefault("USERS_URL", "http://users-svc:8091"),
		httpx.EnvDefault("CATALOG_URL", "http://catalog-svc:8101"),
		deps.Publisher,
		deps.Log,
	)

	instance := httpx.EnvDefault("INSTANCE", "subs-svc")
	r := httpx.NewRouter(httpx.Options{
		Instance: instance,
		ReadOnly: os.Getenv("READ_ONLY") == "true",
		Ready: func(ctx context.Context) error {
			c, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			return deps.Pool.Ping(c)
		},
	},
		httpx.OTelMiddleware("subs-svc"),
		httpx.AccessLogMiddleware(deps.Log),
	)
	svc.Register(r.PathPrefix("").Subrouter())

	if err := httpx.RunHTTP(httpx.EnvDefault("PORT", "8111"), r); err != nil {
		log.Fatal(err)
	}
}
