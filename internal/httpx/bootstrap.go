// Bootstrap-хелперы общие для всех сервисов: подключение к БД с ретраями,
// чтение env, запуск HTTP-сервера.
package httpx

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/samantonio28/subscriber-inf/pkg/config"
	"github.com/sirupsen/logrus"
)

// EnvDefault возвращает значение переменной окружения или значение по умолчанию.
func EnvDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// ConnectPool подключается к Postgres с ретраями (сервисы стартуют раньше БД).
func ConnectPool(ctx context.Context, cfg *config.Config) (*pgxpool.Pool, error) {
	poolCfg, err := cfg.Postgres.ToPgxPoolConfig()
	if err != nil {
		return nil, fmt.Errorf("pool config: %w", err)
	}

	var pool *pgxpool.Pool
	for i := 0; i < 30; i++ {
		pool, err = pgxpool.NewWithConfig(ctx, poolCfg)
		if err == nil {
			pingCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			err = pool.Ping(pingCtx)
			cancel()
			if err == nil {
				return pool, nil
			}
			pool.Close()
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	return nil, fmt.Errorf("postgres unavailable: %w", err)
}

// RunHTTP запускает HTTP-сервер (блокирующий вызов).
func RunHTTP(port string, h http.Handler) error {
	srv := &http.Server{
		Addr:         ":" + port,
		Handler:      h,
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
	}
	fmt.Printf("starting server at :%s\n", port)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

// StdLogger — адаптер logrus для log.Printf-совместимых вызовов.
func StdLogger() *logrus.Logger {
	l := logrus.New()
	l.SetFormatter(&logrus.JSONFormatter{})
	return l
}
