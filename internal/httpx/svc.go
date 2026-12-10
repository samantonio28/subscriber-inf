package httpx

import (
	"context"
	"log"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/samantonio28/subscriber-inf/internal/events"
	"github.com/samantonio28/subscriber-inf/internal/logger"
	"github.com/samantonio28/subscriber-inf/internal/redis"
	"github.com/samantonio28/subscriber-inf/internal/tracing"
	"github.com/samantonio28/subscriber-inf/pkg/config"
)

// Deps — общие зависимости доменного сервиса.
type Deps struct {
	Pool      *pgxpool.Pool
	Redis     *redis.Client
	Publisher *events.Publisher
	Log       logger.Logger
	Shutdown  func()
}

// BootstrapNoDB — вариант для сервисов без своей БД (stats-svc):
// подключает Redis, RabbitMQ (publisher), логгер и трассировку.
func BootstrapNoDB(ctx context.Context, serviceName string) (*Deps, error) {
	redisClient, err := redis.NewRedisClient(EnvDefault("REDIS_URL", "redis:6379"))
	if err != nil {
		return nil, err
	}

	publisher, err := events.NewPublisher(EnvDefault("RABBITMQ_URL", "amqp://guest:guest@rabbitmq:5672/"))
	if err != nil {
		redisClient.Close()
		return nil, err
	}

	logr, err := logger.NewLogrusLogger("logs/access.log")
	if err != nil {
		publisher.Close()
		redisClient.Close()
		return nil, err
	}

	tp, shutdown, err := tracing.Init(ctx, serviceName)
	if err != nil {
		publisher.Close()
		redisClient.Close()
		return nil, err
	}
	_ = tp

	return &Deps{
		Redis:     redisClient,
		Publisher: publisher,
		Log:       logr,
		Shutdown: func() {
			_ = shutdown(ctx)
			publisher.Close()
			redisClient.Close()
		},
	}, nil
}

// Bootstrap подключает зависимости сервиса: Postgres (с ретраями),
// Redis, RabbitMQ, логгер и трассировку. Возвращает Shutdown для defer.
func Bootstrap(ctx context.Context, serviceName string, withRabbit bool) (*Deps, error) {
	cfg, err := config.LoadConfig("configs/database.yaml")
	if err != nil {
		return nil, err
	}
	pool, err := ConnectPool(ctx, cfg)
	if err != nil {
		return nil, err
	}
	log.Printf("[%s] connected to postgres (%s)", serviceName, cfg.Postgres.DBName)

	redisClient, err := redis.NewRedisClient(EnvDefault("REDIS_URL", "redis:6379"))
	if err != nil {
		pool.Close()
		return nil, err
	}

	var publisher *events.Publisher
	if withRabbit {
		publisher, err = events.NewPublisher(EnvDefault("RABBITMQ_URL", "amqp://guest:guest@rabbitmq:5672/"))
		if err != nil {
			redisClient.Close()
			pool.Close()
			return nil, err
		}
	}

	logr, err := logger.NewLogrusLogger("logs/access.log")
	if err != nil {
		if publisher != nil {
			publisher.Close()
		}
		redisClient.Close()
		pool.Close()
		return nil, err
	}

	tp, shutdown, err := tracing.Init(ctx, serviceName)
	if err != nil {
		if publisher != nil {
			publisher.Close()
		}
		redisClient.Close()
		pool.Close()
		return nil, err
	}
	_ = tp // provider установлен глобально внутри Init

	return &Deps{
		Pool:      pool,
		Redis:     redisClient,
		Publisher: publisher,
		Log:       logr,
		Shutdown: func() {
			_ = shutdown(ctx)
			if publisher != nil {
				publisher.Close()
			}
			redisClient.Close()
			pool.Close()
		},
	}, nil
}
