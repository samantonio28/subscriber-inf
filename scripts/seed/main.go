// seed.go — сидирование тестовых данных в три БД SOA-стенда
// (замена монолитного gen_data.go: пишет напрямую в users_db/catalog_db/subs_db).
// Запуск ВНУТРИ сети compose: docker compose run --rm seed
// (образ бэкенда, задача seed — см. docker-compose: service `seed`).
package main

import (
	"context"
	"fmt"
	"log"
	"math/rand"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/samantonio28/subscriber-inf/internal/httpx"
)

func dsn(db string) string {
	host := httpx.EnvDefault("DB_HOST", "postgres")
	return fmt.Sprintf("postgres://postgres:%s@%s:5432/%s?sslmode=disable",
		httpx.EnvDefault("DB_PASSWORD", "secret"), host, db)
}

func connect(ctx context.Context, db string) *pgxpool.Pool {
	pool, err := pgxpool.New(ctx, dsn(db))
	if err != nil {
		log.Fatalf("connect %s: %v", db, err)
	}
	return pool
}

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	users := connect(ctx, "users_db")
	defer users.Close()
	catalog := connect(ctx, "catalog_db")
	defer catalog.Close()
	subs := connect(ctx, "subs_db")
	defer subs.Close()

	usersCount := envInt("SEED_USERS", 200)
	subsCount := envInt("SEED_SUBS", 500)
	paymentsCount := envInt("SEED_PAYMENTS", 500)

	// --- catalog_db: services + plans ---
	for i := 1; i <= 10; i++ {
		_, err := catalog.Exec(ctx, `
			INSERT INTO services (service_name, users_count, has_promocodes)
			VALUES ($1, $2, $3) ON CONFLICT (service_name) DO NOTHING`,
			fmt.Sprintf("Service-%02d", i), rand.Intn(100)+1, rand.Intn(2) == 0)
		must(err, "insert service")
	}
	for sid := 1; sid <= 10; sid++ {
		for _, days := range []int{30, 90, 365} {
			_, err := catalog.Exec(ctx, `
				INSERT INTO subscription_plans (service_id, duration_days, name, price)
				VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING`,
				sid, days, fmt.Sprintf("Plan %dd", days), 100+rand.Intn(900))
			must(err, "insert plan")
		}
	}
	for i := 0; i < 100; i++ {
		_, err := catalog.Exec(ctx, `
			INSERT INTO promocodes (service_id, promocode, discount, max_uses, cur_uses, status, duration_days, expires_at)
			VALUES ($1, $2, $3, 10, 0, 'ACTIVE', 3, NOW() + INTERVAL '30 days')`,
			rand.Intn(10)+1, fmt.Sprintf("S%06d", i), 5+rand.Intn(50))
		must(err, "insert promocode")
	}
	log.Println("catalog_db: 10 services, 30 plans, 100 promocodes")

	// --- users_db: users ---
	for i := 0; i < usersCount; i++ {
		_, err := users.Exec(ctx, `
			INSERT INTO users (user_id, email, password, user_name, age, balance, role)
			VALUES (gen_random_uuid(), $1, $2, $3, $4, $5, 'user')
			ON CONFLICT (email) DO NOTHING`,
			fmt.Sprintf("user%04d@seed.local", i), "secret",
			fmt.Sprintf("User%04d", i), 18+rand.Intn(40), 10000+rand.Intn(50000))
		must(err, "insert user")
	}
	log.Printf("users_db: %d users", usersCount)

	// --- subs_db: subscriptions + payments ---
	// План/имя сервиса — из catalog_db (снапшот service_name денормализуем),
	// user_id — из users_db (межбазовые FK отсутствуют, согласованность на уровне приложения).
	type plan struct {
		id, price, days int
		svcName         string
	}
	rows, err := catalog.Query(ctx, `
		SELECT p.plan_id, p.price, p.duration_days, s.service_name
		FROM subscription_plans p JOIN services s ON s.service_id = p.service_id`)
	must(err, "select plans")
	plans := make([]plan, 0)
	for rows.Next() {
		var p plan
		must(rows.Scan(&p.id, &p.price, &p.days, &p.svcName), "scan plan")
		plans = append(plans, p)
	}
	rows.Close()
	if len(plans) == 0 {
		log.Fatal("no plans seeded")
	}

	userRows, err := users.Query(ctx, `SELECT user_id FROM users ORDER BY user_id`)
	must(err, "select users")
	userIDs := make([]string, 0)
	for userRows.Next() {
		var id string
		must(userRows.Scan(&id), "scan user id")
		userIDs = append(userIDs, id)
	}
	userRows.Close()
	if len(userIDs) == 0 {
		log.Fatal("no users seeded")
	}

	for i := 0; i < subsCount; i++ {
		p := plans[rand.Intn(len(plans))]
		start := time.Date(2024+rand.Intn(2), time.Month(1+rand.Intn(12)), 1, 0, 0, 0, 0, time.UTC)
		end := start.AddDate(0, (p.days+29)/30, 0)
		_, err := subs.Exec(ctx, `
			INSERT INTO subscriptions (user_id, plan_id, price, sub_type, start_date, end_date, service_name)
			VALUES ($1, $2, $3, 'usual', $4, $5, $6)`,
			userIDs[rand.Intn(len(userIDs))], p.id, p.price, start, end, p.svcName)
		must(err, "insert subscription")
	}
	log.Printf("subs_db: %d subscriptions", subsCount)

	for i := 0; i < paymentsCount; i++ {
		_, err := subs.Exec(ctx, `
			INSERT INTO payments (user_id, amount, paym_type)
			VALUES ($1, $2, 'expence')`,
			userIDs[rand.Intn(len(userIDs))], 100+rand.Intn(900))
		must(err, "insert payment")
	}
	log.Printf("subs_db: %d payments", paymentsCount)
	log.Println("seed completed successfully")
}

func envInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		var n int
		if _, err := fmt.Sscanf(v, "%d", &n); err == nil {
			return n
		}
	}
	return def
}

func must(err error, what string) {
	if err != nil {
		log.Fatalf("%s: %v", what, err)
	}
}
