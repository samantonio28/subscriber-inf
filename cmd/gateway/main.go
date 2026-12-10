// gateway — BFF-шлюз: внешние контракты /api/v1 и /api/v2,
// внутренние вызовы к доменным сервисам (users/catalog/subs/stats).
// Режим экземпляра задаётся env GATEWAY_MODE: write | read | mirror —
// от него зависят адреса соседей (какой пул сервиса использовать).
package main

import (
	"context"
	"log"
	nethttp "net/http"
	"os"
	"time"

	"github.com/samantonio28/subscriber-inf/internal/gateway"
	"github.com/samantonio28/subscriber-inf/internal/httpx"
	"github.com/samantonio28/subscriber-inf/internal/svcclient"
)

func main() {
	ctx := context.Background()

	mode := httpx.EnvDefault("GATEWAY_MODE", "write")

	// Адреса соседей по режиму экземпляра (заданы compose'ом).
	defaults := map[string][4]string{
		//        users                  catalog                 subs                   stats
		"write":  {"http://users-svc:8091", "http://catalog-svc:8101", "http://subs-svc:8111", "http://stats-svc:8121"},
		"read":   {"http://users-read1:8092", "http://catalog-read1:8102", "http://subs-read1:8112", "http://stats-svc:8121"},
		"mirror": {"http://users-mirror:8094", "http://catalog-mirror:8104", "http://subs-mirror:8114", "http://stats-svc:8121"},
	}
	d, ok := defaults[mode]
	if !ok {
		log.Fatalf("unknown GATEWAY_MODE %q", mode)
	}
	envURL := func(i int, env string, def string) string { return httpx.EnvDefault(env, def) }

	// Для режима mirror: чтение — mirror-инстансы сервисов (против реплики БД),
	// запись — write-инстансы с правами на запись (требование WebLab #5).
	var users, catalog, subs, stats svcclient.Doer
	if mode == "mirror" {
		users = &svcclient.Split{
			Read:  svcclient.New(envURL(0, "USERS_URL", d[0])),
			Write: svcclient.New(httpx.EnvDefault("USERS_WRITE_URL", "http://users-svc:8091")),
		}
		catalog = &svcclient.Split{
			Read:  svcclient.New(envURL(1, "CATALOG_URL", d[1])),
			Write: svcclient.New(httpx.EnvDefault("CATALOG_WRITE_URL", "http://catalog-svc:8101")),
		}
		subs = &svcclient.Split{
			Read:  svcclient.New(envURL(2, "SUBS_URL", d[2])),
			Write: svcclient.New(httpx.EnvDefault("SUBS_WRITE_URL", "http://subs-svc:8111")),
		}
		stats = svcclient.New(envURL(3, "STATS_URL", d[3]))
	} else {
		users = svcclient.New(envURL(0, "USERS_URL", d[0]))
		catalog = svcclient.New(envURL(1, "CATALOG_URL", d[1]))
		subs = svcclient.New(envURL(2, "SUBS_URL", d[2]))
		stats = svcclient.New(envURL(3, "STATS_URL", d[3]))
	}
	gw := gateway.NewWithClients(users, catalog, subs, stats)

	deps, err := httpx.BootstrapNoDB(ctx, "gateway")
	if err != nil {
		log.Fatal(err)
	}
	defer deps.Shutdown()

	instance := httpx.EnvDefault("INSTANCE", "gateway")
	r := httpx.NewRouter(httpx.Options{
		Instance: instance,
		ReadOnly: os.Getenv("READ_ONLY") == "true",
		Ready: func(ctx context.Context) error {
			// Gateway без своей БД: проверяем доступность downstream (stats).
			c, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			return gw.Stats.Ping(c)
		},
	},
		httpx.OTelMiddleware("gateway"),
		httpx.AccessLogMiddleware(deps.Log),
	)

	// v2 (основной контракт) и v1 (legacy) на одном роутере.
	rV2 := apiv2Handler(gw)
	rV1 := apiv1Handler(gw)
	r.PathPrefix("/api/v2").Handler(rV2)
	r.PathPrefix("/api/v1").Handler(nethttp.StripPrefix("/api/v1", rV1))

	if err := httpx.RunHTTP(httpx.EnvDefault("PORT", "8081"), r); err != nil {
		log.Fatal(err)
	}
}
