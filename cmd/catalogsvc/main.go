// catalog-svc — сервис «Каталог» (catalog_db): services, тарифы, промокоды.
package main

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"time"

	"github.com/samantonio28/subscriber-inf/internal/catalogsvc"
	"github.com/samantonio28/subscriber-inf/internal/events"
	"github.com/samantonio28/subscriber-inf/internal/httpx"
)

func main() {
	ctx := context.Background()

	deps, err := httpx.Bootstrap(ctx, "catalog-svc", true)
	if err != nil {
		log.Fatal(err)
	}
	defer deps.Shutdown()

	svc, err := catalogsvc.New(deps.Pool, deps.Redis, deps.Log)
	if err != nil {
		log.Fatal(err)
	}

	// Консюмер события user.referred: создаёт реферальные промокоды
	// (замена DB-триггера add_referral_promocodes из монолита).
	consumer, err := events.NewConsumer(events.ConsumerOptions{
		URL:         httpx.EnvDefault("RABBITMQ_URL", "amqp://guest:guest@rabbitmq:5672/"),
		Queue:       "catalog.referred",
		RoutingKeys: []string{events.UserReferred},
		Service:     "catalog-svc",
		Dedup:       events.NewRedisDedup(deps.Redis),
		OnDedupSkip: func(ev events.Event) { deps.Log.Info("duplicate event skipped: " + ev.ID) },
	})
	if err != nil {
		log.Fatal(err)
	}
	go func() {
		err := consumer.Run(ctx, func(c context.Context, ev events.Event) error {
			var p events.ReferredPayload
			if err := json.Unmarshal(ev.Payload, &p); err != nil {
				return err
			}
			return svc.HandleReferred(c, p)
		})
		if err != nil {
			log.Printf("[catalog-svc] consumer stopped: %v", err)
		}
	}()

	instance := httpx.EnvDefault("INSTANCE", "catalog-svc")
	r := httpx.NewRouter(httpx.Options{
		Instance: instance,
		ReadOnly: os.Getenv("READ_ONLY") == "true",
		Ready: func(ctx context.Context) error {
			c, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			return deps.Pool.Ping(c)
		},
	},
		httpx.OTelMiddleware("catalog-svc"),
		httpx.AccessLogMiddleware(deps.Log),
	)
	svc.Register(r.PathPrefix("").Subrouter())

	if err := httpx.RunHTTP(httpx.EnvDefault("PORT", "8101"), r); err != nil {
		log.Fatal(err)
	}
}
