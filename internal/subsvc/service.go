// Package subsvc — сервис «Подписки»: владеет subs_db
// (subscriptions, payments). Бизнес-возможность: подписки, покупки (сага),
// платежи, расчёт затрат. Ссылки на users_db/catalog_db — «мягкие»
// (id/имена), валидация через межсервисные вызовы.
package subsvc

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/samantonio28/subscriber-inf/internal/events"
	"github.com/samantonio28/subscriber-inf/internal/logger"
	"github.com/samantonio28/subscriber-inf/internal/redis"
	"github.com/samantonio28/subscriber-inf/internal/svcclient"
)

// Sub — внутреннее представление подписки (DTO внутреннего API).
type Sub struct {
	SubID       int    `json:"sub_id"`
	UserID      string `json:"user_id"`
	PlanID      int    `json:"plan_id"`
	PromocodeID *int   `json:"promocode_id,omitempty"`
	Price       int    `json:"price"`
	SubType     string `json:"sub_type"`
	StartDate   string `json:"start_date"` // 2006-01-02
	EndDate     string `json:"end_date,omitempty"`
	ServiceName string `json:"service_name"` // снапшот, без JOIN catalog_db
}

type purchaseRequest struct {
	UserID         string `json:"user_id"`
	PlanID         int    `json:"plan_id"`
	StartDate      string `json:"start_date,omitempty"` // 2006-01-02; по умолчанию 1-е число текущего месяца
	IdempotencyKey string `json:"idempotency_key"`
}

type patchRequest struct {
	Promocode *string `json:"promocode,omitempty"` // ветка «применить промокод»
	PlanID    *int    `json:"plan_id,omitempty"`
	Price     *int    `json:"price,omitempty"`
	SubType   *string `json:"sub_type,omitempty"`
	StartDate *string `json:"start_date,omitempty"`
	EndDate   *string `json:"end_date,omitempty"`
}

type Service struct {
	pool      *pgxpool.Pool
	redis     *redis.Client
	users     *svcclient.Client
	catalog   *svcclient.Client
	publisher *events.Publisher
	log       logger.Logger
}

func New(pool *pgxpool.Pool, redisClient *redis.Client, usersURL, catalogURL string, publisher *events.Publisher, log logger.Logger) *Service {
	return &Service{
		pool:      pool,
		redis:     redisClient,
		users:     svcclient.New(usersURL),
		catalog:   svcclient.New(catalogURL),
		publisher: publisher,
		log:       log,
	}
}

// ---------- Routes ----------

func (s *Service) Register(r *mux.Router) {
	// Важно: явные пути регистрируем ДО /internal/subs/{id},
	// иначе "total-costs" и "purchase" совпадут с {id}.
	r.HandleFunc("/internal/subs/purchase", s.purchase).Methods(http.MethodPost)
	r.HandleFunc("/internal/subs/total-costs", s.totalCosts).Methods(http.MethodGet)
	r.HandleFunc("/internal/subs", s.listByUser).Methods(http.MethodGet)
	r.HandleFunc("/internal/subs/{id}", s.get).Methods(http.MethodGet)
	r.HandleFunc("/internal/subs/{id}", s.update).Methods(http.MethodPut)
	r.HandleFunc("/internal/subs/{id}", s.patch).Methods(http.MethodPatch)
	r.HandleFunc("/internal/subs/{id}", s.delete).Methods(http.MethodDelete)
	r.HandleFunc("/internal/stats/snapshot", s.snapshot).Methods(http.MethodGet)
}

// ---------- Сага покупки ----------

// purchase — синхронная сага: users (баланс) → subs (подписка+платёж) →
// событие. Идемпотентность по Idempotency-Key (Redis), компенсация —
// возврат баланса при сбое вставки.
func (s *Service) purchase(w http.ResponseWriter, r *http.Request) {
	var req purchaseRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondErr(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	userID, err := uuid.Parse(req.UserID)
	if err != nil || req.PlanID <= 0 {
		respondErr(w, http.StatusBadRequest, "valid user_id and plan_id are required")
		return
	}

	// 1. Идемпотентность: повтор с тем же ключом возвращает прежний результат.
	if req.IdempotencyKey != "" {
		if cached, err := s.redis.Get(r.Context(), "pur:"+req.IdempotencyKey); err == nil && cached != "" {
			var sub Sub
			if json.Unmarshal([]byte(cached), &sub) == nil {
				respondJSON(w, http.StatusOK, sub)
				return
			}
		}
	}

	// 2. Пользователь существует? (users-svc)
	var u struct {
		UserID  string `json:"user_id"`
		Balance int    `json:"balance"`
	}
	if err := s.users.Do(r.Context(), http.MethodGet, "/internal/users/"+userID.String(), nil, &u, ""); err != nil {
		mapUpstream(w, err, "user")
		return
	}

	// 3. План и цена (catalog-svc, с денормализованным service_name).
	var plan struct {
		PlanID       int    `json:"plan_id"`
		ServiceName  string `json:"service_name"`
		DurationDays int    `json:"duration_days"`
		Price        int    `json:"price"`
	}
	if err := s.catalog.Do(r.Context(), http.MethodGet, fmt.Sprintf("/internal/plans/%d", req.PlanID), nil, &plan, ""); err != nil {
		mapUpstream(w, err, "plan")
		return
	}
	if plan.ServiceName == "" {
		respondErr(w, http.StatusConflict, "catalog returned plan without service_name")
		return
	}

	// 4. Даты: старт — 1-е число месяца, конец = старт + ceil(days/30) месяцев.
	start := time.Now()
	if req.StartDate != "" {
		if start, err = time.Parse("2006-01-02", req.StartDate); err != nil {
			respondErr(w, http.StatusBadRequest, "invalid start_date (2006-01-02)")
			return
		}
	}
	start = time.Date(start.Year(), start.Month(), 1, 0, 0, 0, 0, start.Location())
	months := (plan.DurationDays + 29) / 30
	end := start.AddDate(0, months, 0)

	// 5. Списание баланса (users-svc, идемпотентно).
	deductKey := ""
	if req.IdempotencyKey != "" {
		deductKey = req.IdempotencyKey + ":deduct"
	}
	var bal struct {
		Balance int `json:"balance"`
	}
	if err := s.users.Do(r.Context(), http.MethodPost, "/internal/users/"+userID.String()+"/balance",
		map[string]any{"delta": -plan.Price, "reason": "purchase " + plan.ServiceName, "idempotency_key": deductKey}, &bal, ""); err != nil {
		mapUpstream(w, err, "balance")
		return
	}

	// 6. Вставка подписки + платежа (одна транзакция subs_db).
	sub, err := s.insertSubscription(r.Context(), userID, req.PlanID, plan.Price, plan.ServiceName, start, end)
	if err != nil {
		// Компенсация: возврат списания.
		refundKey := ""
		if req.IdempotencyKey != "" {
			refundKey = req.IdempotencyKey + ":refund"
		}
		if rbErr := s.users.Do(context.Background(), http.MethodPost, "/internal/users/"+userID.String()+"/balance",
			map[string]any{"delta": plan.Price, "reason": "refund: purchase failed", "idempotency_key": refundKey}, &bal, ""); rbErr != nil {
			s.log.Error("COMPENSATION FAILED: refund after failed insert", rbErr)
		}
		respondErr(w, http.StatusInternalServerError, "failed to create subscription: "+err.Error())
		return
	}

	// 7. Событие subscription.created (после фиксации; at-least-once).
	payload := events.SubscriptionPayload{
		SubID: sub.SubID, UserID: sub.UserID, ServiceName: sub.ServiceName, Price: sub.Price, SubType: sub.SubType,
	}
	if err := s.publisher.Publish(r.Context(), events.SubscriptionCreated, payload); err != nil {
		s.log.Error("failed to publish subscription.created", err)
	}

	// 8. Кэш идемпотентности.
	if req.IdempotencyKey != "" {
		if raw, err := json.Marshal(sub); err == nil {
			_ = s.redis.Set(r.Context(), "pur:"+req.IdempotencyKey, string(raw), 24*time.Hour)
		}
	}
	respondJSON(w, http.StatusCreated, sub)
}

func (s *Service) insertSubscription(ctx context.Context, userID uuid.UUID, planID, price int, serviceName string, start, end time.Time) (Sub, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Sub{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var subID int
	if err := tx.QueryRow(ctx, `
		INSERT INTO subscriptions (user_id, plan_id, price, sub_type, start_date, end_date, service_name)
		VALUES ($1, $2, $3, 'usual', $4, $5, $6)
		RETURNING sub_id`,
		userID, planID, price, start, end, serviceName).Scan(&subID); err != nil {
		return Sub{}, fmt.Errorf("insert subscription: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO payments (user_id, amount, paym_type)
		VALUES ($1, $2, 'expence')`, userID, price); err != nil {
		return Sub{}, fmt.Errorf("insert payment: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Sub{}, err
	}
	return Sub{
		SubID:       subID,
		UserID:      userID.String(),
		PlanID:      planID,
		Price:       price,
		SubType:     "usual",
		StartDate:   start.Format("2006-01-02"),
		EndDate:     end.Format("2006-01-02"),
		ServiceName: serviceName,
	}, nil
}

// ---------- Применение промокода (cross-service) ----------

// applyPromocode — catalog (промокод) → subs (цена/тип) → catalog (cur_uses+1).
func (s *Service) applyPromocode(ctx context.Context, subID int, value string) (Sub, error) {
	sub, err := s.getSub(ctx, subID)
	if err != nil {
		return Sub{}, err
	}
	if sub.SubType == "promocode" {
		return Sub{}, errors.New("subscription already has promocode")
	}

	var promo struct {
		PromocodeID  int    `json:"promocode_id"`
		Discount     int    `json:"discount"`
		MaxUses      int    `json:"max_uses"`
		CurUses      int    `json:"cur_uses"`
		Status       string `json:"status"`
		ExpiresAt    string `json:"expires_at"`
	}
	if err := s.catalog.Do(ctx, http.MethodGet, "/internal/promocodes/by-value/"+value, nil, &promo, ""); err != nil {
		return Sub{}, err
	}
	if promo.Status != "ACTIVE" {
		return Sub{}, errors.New("promocode is not active")
	}
	if promo.CurUses >= promo.MaxUses {
		return Sub{}, errors.New("promocode usage limit reached")
	}
	if t, err := time.Parse(time.RFC3339, promo.ExpiresAt); err == nil && time.Now().After(t) {
		return Sub{}, errors.New("promocode expired")
	}

	// Сначала меняем подписку, потом счётчик промокода (обратная компенсация проще).
	newPrice := sub.Price * (100 - promo.Discount) / 100
	updated, err := s.updateFields(ctx, subID, &sub, map[string]any{
		"price": newPrice, "sub_type": "promocode", "promocode_id": promo.PromocodeID,
	})
	if err != nil {
		return Sub{}, err
	}

	// Если инкремент не прошёл — откатываем изменение подписки.
	if err := s.catalog.Do(ctx, http.MethodPost, fmt.Sprintf("/internal/promocodes/%d/use", promo.PromocodeID), nil, nil, ""); err != nil {
		if _, rbErr := s.updateFields(ctx, subID, &sub, map[string]any{
			"price": sub.Price, "sub_type": sub.SubType, "promocode_id": nil,
		}); rbErr != nil {
			s.log.Error("COMPENSATION FAILED: revert after failed promo use", rbErr)
		}
		return Sub{}, err
	}
	return updated, nil
}

// ---------- CRUD ----------

func (s *Service) getSub(ctx context.Context, id int) (Sub, error) {
	var sub Sub
	var startDate, endDate sql.NullTime
	var promoID sql.NullInt64
	err := s.pool.QueryRow(ctx, `
		SELECT sub_id, user_id, plan_id, promocode_id, price, sub_type, start_date, end_date, service_name
		FROM subscriptions WHERE sub_id = $1`, id).Scan(
		&sub.SubID, &sub.UserID, &sub.PlanID, &promoID, &sub.Price, &sub.SubType, &startDate, &endDate, &sub.ServiceName)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Sub{}, errNotFound
		}
		return Sub{}, err
	}
	if promoID.Valid {
		v := int(promoID.Int64)
		sub.PromocodeID = &v
	}
	if startDate.Valid {
		sub.StartDate = startDate.Time.Format("2006-01-02")
	}
	if endDate.Valid {
		sub.EndDate = endDate.Time.Format("2006-01-02")
	}
	return sub, nil
}

func (s *Service) get(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(mux.Vars(r)["id"])
	if err != nil {
		respondErr(w, http.StatusBadRequest, "invalid sub_id")
		return
	}
	sub, err := s.getSub(r.Context(), id)
	if err != nil {
		mapLocal(w, err)
		return
	}
	respondJSON(w, http.StatusOK, sub)
}

func (s *Service) listByUser(w http.ResponseWriter, r *http.Request) {
	userID := r.URL.Query().Get("user_id")
	if _, err := uuid.Parse(userID); err != nil {
		respondErr(w, http.StatusBadRequest, "valid user_id query param is required")
		return
	}
	rows, err := s.pool.Query(r.Context(), `
		SELECT sub_id, user_id, plan_id, promocode_id, price, sub_type, start_date, end_date, service_name
		FROM subscriptions WHERE user_id = $1 ORDER BY sub_id`, userID)
	if err != nil {
		respondErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := make([]Sub, 0)
	for rows.Next() {
		var sub Sub
		var startDate, endDate sql.NullTime
		var promoID sql.NullInt64
		if err := rows.Scan(&sub.SubID, &sub.UserID, &sub.PlanID, &promoID, &sub.Price, &sub.SubType, &startDate, &endDate, &sub.ServiceName); err != nil {
			respondErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if promoID.Valid {
			v := int(promoID.Int64)
			sub.PromocodeID = &v
		}
		if startDate.Valid {
			sub.StartDate = startDate.Time.Format("2006-01-02")
		}
		if endDate.Valid {
			sub.EndDate = endDate.Time.Format("2006-01-02")
		}
		out = append(out, sub)
	}
	respondJSON(w, http.StatusOK, out)
}

// updateFields — динамический UPDATE (частичное обновление).
// nullFields — явно передать NULL (например, promocode_id при откате).
func (s *Service) updateFields(ctx context.Context, id int, current *Sub, fields map[string]any) (Sub, error) {
	set := make([]string, 0, len(fields))
	args := make([]any, 0, len(fields)+1)
	pos := 1
	for col, val := range fields {
		if val == nil {
			set = append(set, fmt.Sprintf("%s = NULL", col))
			continue
		}
		// Даты приходят строками "2006-01-02" — конвертируем в time.Time для DATE-колонок.
		if (col == "start_date" || col == "end_date") {
			if str, ok := val.(string); ok {
				if t, err := time.Parse("2006-01-02", str); err == nil {
					val = t
				}
			}
		}
		set = append(set, fmt.Sprintf("%s = $%d", col, pos))
		args = append(args, val)
		pos++
	}
	if len(set) == 0 {
		return *current, nil
	}
	args = append(args, id)
	tag, err := s.pool.Exec(ctx,
		"UPDATE subscriptions SET "+strings.Join(set, ", ")+" WHERE sub_id = $"+strconv.Itoa(pos), args...)
	if err != nil {
		return Sub{}, err
	}
	if tag.RowsAffected() == 0 {
		return Sub{}, errNotFound
	}
	return s.getSub(ctx, id)
}

func (s *Service) update(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(mux.Vars(r)["id"])
	if err != nil {
		respondErr(w, http.StatusBadRequest, "invalid sub_id")
		return
	}
	var req patchRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondErr(w, http.StatusBadRequest, "invalid body")
		return
	}
	sub, err := s.getSub(r.Context(), id)
	if err != nil {
		mapLocal(w, err)
		return
	}
	fields := map[string]any{}
	if req.PlanID != nil && *req.PlanID > 0 {
		fields["plan_id"] = *req.PlanID
	}
	if req.Price != nil && *req.Price > 0 {
		fields["price"] = *req.Price
	}
	if req.SubType != nil {
		fields["sub_type"] = *req.SubType
	}
	if req.StartDate != nil {
		t, err := time.Parse("2006-01-02", *req.StartDate)
		if err != nil || t.Day() != 1 {
			respondErr(w, http.StatusBadRequest, "start_date must be 2006-01-02 with day=1")
			return
		}
		fields["start_date"] = t.Format("2006-01-02")
	}
	if req.EndDate != nil && *req.EndDate != "" {
		t, err := time.Parse("2006-01-02", *req.EndDate)
		if err != nil || t.Day() != 1 {
			respondErr(w, http.StatusBadRequest, "end_date must be 2006-01-02 with day=1")
			return
		}
		fields["end_date"] = t.Format("2006-01-02")
	}
	updated, err := s.updateFields(r.Context(), id, &sub, fields)
	if err != nil {
		mapLocal(w, err)
		return
	}
	s.publishUpdated(r, updated)
	respondJSON(w, http.StatusOK, updated)
}

func (s *Service) patch(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(mux.Vars(r)["id"])
	if err != nil {
		respondErr(w, http.StatusBadRequest, "invalid sub_id")
		return
	}
	var req patchRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondErr(w, http.StatusBadRequest, "invalid body")
		return
	}

	// Ветка «применить промокод» — cross-service сценарий.
	if req.Promocode != nil && *req.Promocode != "" {
		sub, err := s.applyPromocode(r.Context(), id, *req.Promocode)
		if err != nil {
			mapLocal(w, err)
			return
		}
		s.publishUpdated(r, sub)
		respondJSON(w, http.StatusOK, sub)
		return
	}
	// Иначе — обычное частичное обновление.
	s.update(w, r)
}

func (s *Service) delete(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(mux.Vars(r)["id"])
	if err != nil {
		respondErr(w, http.StatusBadRequest, "invalid sub_id")
		return
	}
	sub, err := s.getSub(r.Context(), id)
	if err != nil {
		mapLocal(w, err)
		return
	}
	tag, err := s.pool.Exec(r.Context(), `DELETE FROM subscriptions WHERE sub_id = $1`, id)
	if err != nil {
		respondErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if tag.RowsAffected() == 0 {
		mapLocal(w, errNotFound)
		return
	}
	payload := events.SubscriptionPayload{SubID: sub.SubID, UserID: sub.UserID, ServiceName: sub.ServiceName, Price: sub.Price, SubType: sub.SubType}
	if err := s.publisher.Publish(r.Context(), events.SubscriptionDeleted, payload); err != nil {
		s.log.Error("failed to publish subscription.deleted", err)
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---------- Total costs ----------

// totalCosts — расчёт по снапшоту service_name (JOIN catalog_db не нужен).
func (s *Service) totalCosts(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	userID, err := uuid.Parse(q.Get("user_id"))
	if err != nil {
		respondErr(w, http.StatusBadRequest, "valid user_id is required")
		return
	}
	start, err := time.Parse("2006-01-02", firstOfMonthStr())
	if q.Get("start_date") != "" {
		start, err = time.Parse("2006-01-02", q.Get("start_date"))
	}
	if err != nil {
		respondErr(w, http.StatusBadRequest, "invalid start_date")
		return
	}
	end := start
	if q.Get("end_date") != "" {
		if end, err = time.Parse("2006-01-02", q.Get("end_date")); err != nil {
			respondErr(w, http.StatusBadRequest, "invalid end_date")
			return
		}
		if end.Before(start) {
			respondErr(w, http.StatusBadRequest, "end_date before start_date")
			return
		}
	} else {
		now := time.Now()
		end = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	}

	subs, err := s.userSubs(r.Context(), userID)
	if err != nil {
		respondErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	subType := q.Get("sub_type")
	serviceName := q.Get("service_name")

	total := 0
	matched := make([]Sub, 0, len(subs))
	for _, sub := range subs {
		if subType != "" && sub.SubType != subType {
			continue
		}
		if serviceName != "" && sub.ServiceName != serviceName {
			continue
		}
		st, _ := time.Parse("2006-01-02", sub.StartDate)
		en := time.Now()
		if sub.EndDate != "" {
			en, _ = time.Parse("2006-01-02", sub.EndDate)
		}
		if st.Before(start) {
			st = start
		}
		if en.After(end) {
			en = end
		}
		months := int(en.Month()) - int(st.Month()) + 12*(en.Year()-st.Year())
		if months < 0 {
			continue
		}
		total += sub.Price * months
		matched = append(matched, sub)
	}
	respondJSON(w, http.StatusOK, map[string]any{"total": total, "subscriptions": matched})
}

func (s *Service) userSubs(ctx context.Context, userID uuid.UUID) ([]Sub, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT sub_id, user_id, plan_id, promocode_id, price, sub_type, start_date, end_date, service_name
		FROM subscriptions WHERE user_id = $1 ORDER BY sub_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Sub, 0)
	for rows.Next() {
		var sub Sub
		var startDate, endDate sql.NullTime
		var promoID sql.NullInt64
		if err := rows.Scan(&sub.SubID, &sub.UserID, &sub.PlanID, &promoID, &sub.Price, &sub.SubType, &startDate, &endDate, &sub.ServiceName); err != nil {
			return nil, err
		}
		if promoID.Valid {
			v := int(promoID.Int64)
			sub.PromocodeID = &v
		}
		if startDate.Valid {
			sub.StartDate = startDate.Time.Format("2006-01-02")
		}
		if endDate.Valid {
			sub.EndDate = endDate.Time.Format("2006-01-02")
		}
		out = append(out, sub)
	}
	return out, rows.Err()
}

// ---------- Stats snapshot (для stats-svc) ----------

func (s *Service) snapshot(w http.ResponseWriter, r *http.Request) {
	rows, err := s.pool.Query(r.Context(), `
		SELECT service_name,
		       COUNT(*) AS total_subs,
		       COUNT(CASE WHEN end_date IS NULL OR end_date >= CURRENT_DATE THEN 1 END) AS active_subs,
		       COALESCE(SUM(price), 0) AS revenue
		FROM subscriptions GROUP BY service_name ORDER BY revenue DESC`)
	if err != nil {
		respondErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	type svcStat struct {
		ServiceName string `json:"service_name"`
		TotalSubs   int    `json:"total_subs"`
		ActiveSubs  int    `json:"active_subs"`
		Revenue     int    `json:"revenue"`
	}
	out := make([]svcStat, 0)
	for rows.Next() {
		var st svcStat
		if err := rows.Scan(&st.ServiceName, &st.TotalSubs, &st.ActiveSubs, &st.Revenue); err != nil {
			respondErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		out = append(out, st)
	}
	respondJSON(w, http.StatusOK, out)
}

// ---------- helpers ----------

func (s *Service) publishUpdated(r *http.Request, sub Sub) {
	payload := events.SubscriptionPayload{SubID: sub.SubID, UserID: sub.UserID, ServiceName: sub.ServiceName, Price: sub.Price, SubType: sub.SubType}
	if err := s.publisher.Publish(r.Context(), events.SubscriptionUpdated, payload); err != nil {
		s.log.Error("failed to publish subscription.updated", err)
	}
}

func firstOfMonthStr() string {
	now := time.Now()
	return time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location()).Format("2006-01-02")
}

var errNotFound = errors.New("not found")

func mapLocal(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errNotFound):
		respondErr(w, http.StatusNotFound, "subscription not found")
	case errors.Is(err, context.DeadlineExceeded):
		respondErr(w, http.StatusGatewayTimeout, "upstream timeout")
	default:
		respondErr(w, http.StatusInternalServerError, err.Error())
	}
}

// mapUpstream транслирует ошибку межсервисного вызова в ответ gateway.
func mapUpstream(w http.ResponseWriter, err error, what string) {
	var svcErr *svcclient.Error
	if errors.As(err, &svcErr) {
		respondErr(w, svcErr.Status, what+": "+svcErr.Message)
		return
	}
	// Сетевая недоступность сервиса после ретраев.
	respondErr(w, http.StatusServiceUnavailable, what+" service unavailable: "+err.Error())
}

func respondJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func respondErr(w http.ResponseWriter, status int, msg string) {
	respondJSON(w, status, map[string]string{"message": msg})
}
