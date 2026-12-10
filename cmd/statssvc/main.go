// stats-svc — сервис «Статистика»: Redis read model + события RabbitMQ.
package main

import (
	"context"
	"log"
	"net/http"

	"github.com/samantonio28/subscriber-inf/internal/events"
	"github.com/samantonio28/subscriber-inf/internal/httpx"
	"github.com/samantonio28/subscriber-inf/internal/statssvc"
)

func main() {
	ctx := context.Background()

	// stats-svc без Postgres: bootstrap с pool = nil упростим —
	// подключаем только Redis/RabbitMQ/логгер/трейсинг.
	deps, err := httpx.BootstrapNoDB(ctx, "stats-svc")
	if err != nil {
		log.Fatal(err)
	}
	defer deps.Shutdown()

	svc := statssvc.New(
		deps.Redis,
		httpx.EnvDefault("USERS_URL", "http://users-svc:8091"),
		httpx.EnvDefault("CATALOG_URL", "http://catalog-svc:8101"),
		httpx.EnvDefault("SUBS_URL", "http://subs-svc:8111"),
		deps.Log,
	)

	// Консюмер подписочных событий: конкурентный (3 экземпляра делят очередь),
	// идемпотентный по event_id, инвалидирует кэш статистики.
	consumer, err := events.NewConsumer(events.ConsumerOptions{
		URL:         httpx.EnvDefault("RABBITMQ_URL", "amqp://guest:guest@rabbitmq:5672/"),
		Queue:       "stats.events",
		RoutingKeys: []string{events.SubscriptionCreated, events.SubscriptionUpdated, events.SubscriptionDeleted, events.UserReferred},
		Service:     "stats-svc",
		Dedup:       events.NewRedisDedup(deps.Redis),
		OnDedupSkip: func(ev events.Event) { deps.Log.Info("duplicate event skipped: " + ev.ID) },
	})
	if err != nil {
		log.Fatal(err)
	}
	go func() {
		err := consumer.Run(ctx, func(c context.Context, ev events.Event) error {
			return svc.Invalidate(c, ev)
		})
		if err != nil {
			log.Printf("[stats-svc] consumer stopped: %v", err)
		}
	}()

	instance := httpx.EnvDefault("INSTANCE", "stats-svc")
	r := httpx.NewRouter(httpx.Options{Instance: instance},
		httpx.OTelMiddleware("stats-svc"),
		httpx.AccessLogMiddleware(deps.Log),
	)
	r.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	svc.Register(r.PathPrefix("").Subrouter())

	if err := httpx.RunHTTP(httpx.EnvDefault("PORT", "8121"), r); err != nil {
		log.Fatal(err)
	}
}
