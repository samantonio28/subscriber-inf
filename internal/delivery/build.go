package delivery

import (
	"fmt"
	"net/http"

	"github.com/gorilla/mux"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/samantonio28/subscriber-inf/internal/api"
	"github.com/samantonio28/subscriber-inf/internal/domain"
	"github.com/samantonio28/subscriber-inf/internal/logger"
	"github.com/samantonio28/subscriber-inf/internal/redis"
	"github.com/samantonio28/subscriber-inf/internal/service"
	serviceredis "github.com/samantonio28/subscriber-inf/internal/service/redis"
)

// BuildHandler собирает полный HTTP-обработчик приложения (репозитории →
// usecases → HTTP-хендлеры → middleware) из уже готовых соединений к
// PostgreSQL и Redis.
//
// Разделение на BuildHandler + App нужно, чтобы E2E-тест мог собрать тот же
// самый сервер, но с соединениями, указывающими на тестовый стенд
// (отдельные инстансы PostgreSQL/Redis из docker-compose.test.yml), а не на
// продакшн-конфиг.
func BuildHandler(pool *pgxpool.Pool, redisClient *redis.Client, lg *logger.LogrusLogger) (http.Handler, error) {
	// Репозитории и кэши создаются по одному шаблону: конструктор + проверка ошибки.
	// Список «имя → конструктор» прогоняется через цикл, что держит цикломатическую
	// сложность функции константой независимо от числа зависимостей (ЛР №7).
	type namedDep struct {
		name string
		make func() (any, error)
	}
	deps := []namedDep{
		{"SubRepo", func() (any, error) { return service.NewSubRepo(pool) }},
		{"PromocodeRepo", func() (any, error) { return service.NewPromocodeRepo(pool) }},
		{"SubscriptionPlanRepo", func() (any, error) { return service.NewSubscriptionPlanRepo(pool) }},
		{"UserRepo", func() (any, error) { return service.NewUserRepo(pool) }},
		{"PaymentRepo", func() (any, error) { return service.NewPaymentRepo(pool) }},
		{"UserServiceRepo", func() (any, error) { return service.NewUserServiceRepo(pool) }},
		{"StatsService", func() (any, error) { return service.NewStatsService(pool, redisClient) }},
		{"SubscriptionPlanCache", func() (any, error) { return serviceredis.NewSubscriptionPlanCache(redisClient) }},
		{"PromocodeCache", func() (any, error) { return serviceredis.NewPromocodeCache(redisClient) }},
	}
	built := make(map[string]any, len(deps))
	for _, d := range deps {
		v, err := d.make()
		if err != nil {
			return nil, fmt.Errorf("failed to create %s: %w", d.name, err)
		}
		built[d.name] = v
	}

	repo := built["SubRepo"].(domain.SubscriptionRepository)
	promoRepo := built["PromocodeRepo"].(domain.PromocodeRepository)
	planRepo := built["SubscriptionPlanRepo"].(domain.SubscriptionPlanRepository)
	userRepo := built["UserRepo"].(domain.UserRepository)
	paymentRepo := built["PaymentRepo"].(domain.PaymentRepository)
	userServiceRepo := built["UserServiceRepo"].(domain.UserServiceRepository)
	statsService := built["StatsService"].(*service.StatsService)
	planCache := built["SubscriptionPlanCache"].(*serviceredis.SubscriptionPlanCache)
	promoCache := built["PromocodeCache"].(*serviceredis.PromocodeCache)

	serverImpl, err := NewSubsServer(repo, promoRepo, planRepo, planCache, promoCache, statsService, userRepo, paymentRepo, userServiceRepo, redisClient, lg)
	if err != nil {
		return nil, err
	}

	r := api.Handler(serverImpl)

	rWithMiddleware := mux.NewRouter()
	// ЛР №6: спан OpenTelemetry на каждый запрос (no-op, если TRACING_ENABLED=false).
	rWithMiddleware.Use(TracingMiddleware())
	rWithMiddleware.Use(CORSMiddleware())
	rWithMiddleware.Use(AuthMiddleware(userRepo))
	rWithMiddleware.Use(AccessLogMiddleware(lg))
	rWithMiddleware.PathPrefix("/").Handler(r)

	return rWithMiddleware, nil
}
