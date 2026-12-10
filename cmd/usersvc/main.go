// users-svc — сервис «Пользователи» (users_db).
package main

import (
	"context"
	"log"
	"os"
	"time"

	"github.com/samantonio28/subscriber-inf/internal/httpx"
	"github.com/samantonio28/subscriber-inf/internal/usersvc"
)

func main() {
	ctx := context.Background()

	deps, err := httpx.Bootstrap(ctx, "users-svc", true)
	if err != nil {
		log.Fatal(err)
	}
	defer deps.Shutdown()

	svc, err := usersvc.New(deps.Pool, deps.Redis, deps.Publisher, deps.Log)
	if err != nil {
		log.Fatal(err)
	}

	instance := httpx.EnvDefault("INSTANCE", "users-svc")
	r := httpx.NewRouter(httpx.Options{
		Instance: instance,
		ReadOnly: os.Getenv("READ_ONLY") == "true",
		Ready: func(ctx context.Context) error {
			c, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			return deps.Pool.Ping(c)
		},
	},
		httpx.OTelMiddleware("users-svc"),
		httpx.AccessLogMiddleware(deps.Log),
	)
	svc.Register(r.PathPrefix("").Subrouter())

	if err := httpx.RunHTTP(httpx.EnvDefault("PORT", "8091"), r); err != nil {
		log.Fatal(err)
	}
}
