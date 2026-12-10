// Package catalogsvc — сервис «Каталог»: владеет catalog_db
// (services, subscription_plans, promocodes) и Redis-кэшами тарифов/промокодов.
// Бизнес-возможность: каталог онлайн-сервисов, тарифы, промокоды.
package catalogsvc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/gorilla/mux"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/samantonio28/subscriber-inf/internal/domain"
	"github.com/samantonio28/subscriber-inf/internal/events"
	"github.com/samantonio28/subscriber-inf/internal/logger"
	"github.com/samantonio28/subscriber-inf/internal/redis"
	"github.com/samantonio28/subscriber-inf/internal/service"
	serviceredis "github.com/samantonio28/subscriber-inf/internal/service/redis"
)

type Service struct {
	services domain.ServiceRepository
	plans    domain.SubscriptionPlanRepository
	promos   domain.PromocodeRepository
	planCach *serviceredis.SubscriptionPlanCache
	promoCac *serviceredis.PromocodeCache
	pool     *pgxpool.Pool
	log      logger.Logger
}

func New(pool *pgxpool.Pool, redisClient *redis.Client, log logger.Logger) (*Service, error) {
	services, err := service.NewServiceRepo(pool)
	if err != nil {
		return nil, err
	}
	plans, err := service.NewSubscriptionPlanRepo(pool)
	if err != nil {
		return nil, err
	}
	promos, err := service.NewPromocodeRepo(pool)
	if err != nil {
		return nil, err
	}
	planCach, err := serviceredis.NewSubscriptionPlanCache(redisClient)
	if err != nil {
		return nil, err
	}
	promoCac, err := serviceredis.NewPromocodeCache(redisClient)
	if err != nil {
		return nil, err
	}
	return &Service{services: services, plans: plans, promos: promos, planCach: planCach, promoCac: promoCac, pool: pool, log: log}, nil
}

// ---------- DTO (внутренний контракт, documentation/contracts/internal-api.md) ----------

type serviceResponse struct {
	ServiceID     int    `json:"service_id"`
	ServiceName   string `json:"service_name"`
	UsersCount    int    `json:"users_count"`
	HasPromocodes bool   `json:"has_promocodes"`
}

type planResponse struct {
	PlanID       int    `json:"plan_id"`
	ServiceID    int    `json:"service_id"`
	ServiceName  string `json:"service_name,omitempty"` // обогащается для саги покупки
	Name         string `json:"name"`
	DurationDays int    `json:"duration_days"`
	Price        int    `json:"price"`
}

type promocodeResponse struct {
	PromocodeID  int     `json:"promocode_id"`
	ServiceID    int     `json:"service_id"`
	Value        string  `json:"value"`
	PlanID       *int    `json:"plan_id,omitempty"`
	Discount     int     `json:"discount"`
	MaxUses      int     `json:"max_uses"`
	CurUses      int     `json:"cur_uses"`
	Status       string  `json:"status"`
	DurationDays int     `json:"duration_days"`
	ExpiresAt    *string `json:"expires_at,omitempty"`
}

func toServiceResponse(s domain.Service) serviceResponse {
	return serviceResponse{ServiceID: s.ServiceID, ServiceName: s.ServiceName, UsersCount: s.UsersCount, HasPromocodes: s.HasPromocodes}
}

func toPlanResponse(p domain.SubscriptionPlan) planResponse {
	return planResponse{PlanID: int(p.PlanID), ServiceID: p.ServiceID, Name: p.Name, DurationDays: p.DurationDays, Price: p.Price}
}

func toPromocodeResponse(p domain.Promocode) promocodeResponse {
	out := promocodeResponse{
		PromocodeID:  int(p.PromocodeID),
		ServiceID:    p.ServiceID,
		Value:        p.Value,
		PlanID:       p.PlanID,
		Discount:     p.Discount,
		MaxUses:      p.MaxUses,
		CurUses:      p.CurUses,
		Status:       string(p.Status),
		DurationDays: p.DurationDays,
	}
	if !p.ExpiresAt.IsZero() {
		t := p.ExpiresAt.Format(time.RFC3339)
		out.ExpiresAt = &t
	}
	return out
}

// ---------- Routes ----------

func (s *Service) Register(r *mux.Router) {
	// services
	r.HandleFunc("/internal/services", s.createService).Methods(http.MethodPost)
	r.HandleFunc("/internal/services", s.listServices).Methods(http.MethodGet)
	r.HandleFunc("/internal/services/{id}", s.getService).Methods(http.MethodGet)
	r.HandleFunc("/internal/services/{id}", s.updateService).Methods(http.MethodPut)
	r.HandleFunc("/internal/services/{id}", s.deleteService).Methods(http.MethodDelete)
	// plans
	r.HandleFunc("/internal/plans", s.createPlan).Methods(http.MethodPost)
	r.HandleFunc("/internal/plans", s.listPlans).Methods(http.MethodGet)
	r.HandleFunc("/internal/plans/{id}", s.getPlan).Methods(http.MethodGet)
	r.HandleFunc("/internal/plans/{id}", s.updatePlan).Methods(http.MethodPut)
	r.HandleFunc("/internal/plans/{id}", s.deletePlan).Methods(http.MethodDelete)
	// promocodes
	r.HandleFunc("/internal/promocodes", s.createPromocode).Methods(http.MethodPost)
	r.HandleFunc("/internal/promocodes", s.listPromocodes).Methods(http.MethodGet)
	r.HandleFunc("/internal/promocodes/{id}", s.getPromocode).Methods(http.MethodGet)
	r.HandleFunc("/internal/promocodes/by-value/{value}", s.getPromocodeByValue).Methods(http.MethodGet)
	r.HandleFunc("/internal/promocodes/{id}", s.updatePromocode).Methods(http.MethodPut)
	r.HandleFunc("/internal/promocodes/{id}", s.deletePromocode).Methods(http.MethodDelete)
	r.HandleFunc("/internal/promocodes/{id}/use", s.usePromocode).Methods(http.MethodPost)
	// события и статистика
	r.HandleFunc("/internal/events/referred", s.onReferred).Methods(http.MethodPost)
	r.HandleFunc("/internal/stats/snapshot", s.snapshot).Methods(http.MethodGet)
}

// ---------- Services ----------

func (s *Service) createService(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ServiceName   string `json:"service_name"`
		UsersCount    int    `json:"users_count"`
		HasPromocodes bool   `json:"has_promocodes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ServiceName == "" {
		respondErr(w, http.StatusBadRequest, "service_name is required")
		return
	}
	id, err := s.services.StoreService(r.Context(), domain.Service{
		ServiceName: req.ServiceName, UsersCount: req.UsersCount, HasPromocodes: req.HasPromocodes,
	})
	if err != nil {
		respondErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	svc, _ := s.services.GetService(r.Context(), id)
	respondJSON(w, http.StatusCreated, toServiceResponse(svc))
}

func (s *Service) listServices(w http.ResponseWriter, r *http.Request) {
	list, err := s.services.ListServices(r.Context())
	if err != nil {
		respondErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]serviceResponse, 0, len(list))
	for _, s2 := range list {
		out = append(out, toServiceResponse(s2))
	}
	respondJSON(w, http.StatusOK, out)
}

func (s *Service) getService(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(mux.Vars(r)["id"])
	if err != nil {
		respondErr(w, http.StatusBadRequest, "invalid service_id")
		return
	}
	svc, err := s.services.GetService(r.Context(), id)
	if err != nil {
		respondErr(w, http.StatusNotFound, "service not found")
		return
	}
	respondJSON(w, http.StatusOK, toServiceResponse(svc))
}

func (s *Service) updateService(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(mux.Vars(r)["id"])
	if err != nil {
		respondErr(w, http.StatusBadRequest, "invalid service_id")
		return
	}
	var req struct {
		ServiceName   string `json:"service_name"`
		UsersCount    int    `json:"users_count"`
		HasPromocodes bool   `json:"has_promocodes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ServiceName == "" {
		respondErr(w, http.StatusBadRequest, "service_name is required")
		return
	}
	if err := s.services.UpdateService(r.Context(), domain.Service{
		ServiceID: id, ServiceName: req.ServiceName, UsersCount: req.UsersCount, HasPromocodes: req.HasPromocodes,
	}); err != nil {
		respondErr(w, http.StatusNotFound, "service not found")
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"service_id": id, "updated": true})
}

func (s *Service) deleteService(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(mux.Vars(r)["id"])
	if err != nil {
		respondErr(w, http.StatusBadRequest, "invalid service_id")
		return
	}
	if err := s.services.DeleteService(r.Context(), id); err != nil {
		respondErr(w, http.StatusNotFound, "service not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---------- Plans ----------

func (s *Service) createPlan(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ServiceID    int    `json:"service_id"`
		Name         string `json:"name"`
		DurationDays int    `json:"duration_days"`
		Price        int    `json:"price"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Name == "" || req.ServiceID <= 0 {
		respondErr(w, http.StatusBadRequest, "service_id, name, duration_days and price are required")
		return
	}
	// Ссылка на service_id валидна по определению: план создаётся в той же БД (FK).
	id, err := s.plans.Create(r.Context(), domain.SubscriptionPlan{
		ServiceID: req.ServiceID, Name: req.Name, DurationDays: req.DurationDays, Price: req.Price,
	})
	if err != nil {
		if errors.Is(err, domain.ErrSubscriptionPlanNotFound) || isForeignKeyViolation(err) {
			respondErr(w, http.StatusBadRequest, "service not found")
			return
		}
		respondErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	plan, _ := s.plans.GetByID(r.Context(), id)
	respondJSON(w, http.StatusCreated, toPlanResponse(plan))
}

func (s *Service) listPlans(w http.ResponseWriter, r *http.Request) {
	list, err := s.plans.GetAll(r.Context())
	if err != nil {
		respondErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]planResponse, 0, len(list))
	for _, p := range list {
		out = append(out, toPlanResponse(p))
	}
	respondJSON(w, http.StatusOK, out)
}

// getPlan возвращает план с обогащением service_name — этот ответ
// subs-svc использует в саге покупки (денормализация service_name).
func (s *Service) getPlan(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(mux.Vars(r)["id"])
	if err != nil {
		respondErr(w, http.StatusBadRequest, "invalid plan_id")
		return
	}
	plan, err := s.planCach.GetSubscriptionPlan(r.Context(), strconv.Itoa(id))
	if err != nil {
		plan, err = s.plans.GetByID(r.Context(), domain.PlanID(id))
		if err != nil {
			respondErr(w, http.StatusNotFound, "plan not found")
			return
		}
		_ = s.planCach.SetSubscriptionPlan(r.Context(), strconv.Itoa(id), plan, 5*time.Minute)
	}
	resp := toPlanResponse(plan)
	if svc, err := s.services.GetService(r.Context(), plan.ServiceID); err == nil {
		resp.ServiceName = svc.ServiceName
	}
	respondJSON(w, http.StatusOK, resp)
}

func (s *Service) updatePlan(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(mux.Vars(r)["id"])
	if err != nil {
		respondErr(w, http.StatusBadRequest, "invalid plan_id")
		return
	}
	var req struct {
		ServiceID    int    `json:"service_id"`
		Name         string `json:"name"`
		DurationDays int    `json:"duration_days"`
		Price        int    `json:"price"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Name == "" {
		respondErr(w, http.StatusBadRequest, "name, service_id, duration_days and price are required")
		return
	}
	if err := s.plans.Update(r.Context(), domain.SubscriptionPlan{
		PlanID: domain.PlanID(id), ServiceID: req.ServiceID, Name: req.Name, DurationDays: req.DurationDays, Price: req.Price,
	}); err != nil {
		respondErr(w, http.StatusNotFound, "plan not found")
		return
	}
	_ = s.planCach.DeleteSubscriptionPlan(r.Context(), strconv.Itoa(id))
	respondJSON(w, http.StatusOK, map[string]any{"plan_id": id, "updated": true})
}

func (s *Service) deletePlan(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(mux.Vars(r)["id"])
	if err != nil {
		respondErr(w, http.StatusBadRequest, "invalid plan_id")
		return
	}
	if err := s.plans.Delete(r.Context(), domain.PlanID(id)); err != nil {
		respondErr(w, http.StatusNotFound, "plan not found")
		return
	}
	_ = s.planCach.DeleteSubscriptionPlan(r.Context(), strconv.Itoa(id))
	w.WriteHeader(http.StatusNoContent)
}

// ---------- Promocodes ----------

func (s *Service) createPromocode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ServiceID    int     `json:"service_id"`
		Value        string  `json:"value"`
		PlanID       *int    `json:"plan_id"`
		Discount     int     `json:"discount"`
		MaxUses      int     `json:"max_uses"`
		DurationDays int     `json:"duration_days"`
		ExpiresAt    *string `json:"expires_at"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Value == "" {
		respondErr(w, http.StatusBadRequest, "value and service_id are required")
		return
	}
	pc := domain.Promocode{
		ServiceID: req.ServiceID,
		Value:     req.Value,
		PlanID:    req.PlanID,
		Discount:  req.Discount,
		MaxUses:   req.MaxUses,
		Status:    domain.PromocodeStatusActive,
	}
	if pc.MaxUses == 0 {
		pc.MaxUses = 1
	}
	pc.DurationDays = req.DurationDays
	if pc.DurationDays == 0 {
		pc.DurationDays = 3
	}
	if req.ExpiresAt != nil {
		t, err := time.Parse(time.RFC3339, *req.ExpiresAt)
		if err != nil {
			respondErr(w, http.StatusBadRequest, "invalid expires_at (RFC3339)")
			return
		}
		pc.ExpiresAt = t
	} else {
		pc.ExpiresAt = time.Now().Add(30 * 24 * time.Hour)
	}
	id, err := s.promos.Create(r.Context(), pc)
	if err != nil {
		respondErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	created, _ := s.promos.GetByID(r.Context(), id)
	respondJSON(w, http.StatusCreated, toPromocodeResponse(created))
}

func (s *Service) listPromocodes(w http.ResponseWriter, r *http.Request) {
	list, err := s.promos.GetAll(r.Context())
	if err != nil {
		respondErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]promocodeResponse, 0, len(list))
	for _, p := range list {
		out = append(out, toPromocodeResponse(p))
	}
	respondJSON(w, http.StatusOK, out)
}

func (s *Service) getPromocode(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(mux.Vars(r)["id"])
	if err != nil {
		respondErr(w, http.StatusBadRequest, "invalid promocode_id")
		return
	}
	pc, err := s.promoCac.GetPromocode(r.Context(), strconv.Itoa(id))
	if err != nil {
		pc, err = s.promos.GetByID(r.Context(), domain.PromocodeID(id))
		if err != nil {
			respondErr(w, http.StatusNotFound, "promocode not found")
			return
		}
		_ = s.promoCac.SetPromocode(r.Context(), strconv.Itoa(id), pc, 5*time.Minute)
	}
	respondJSON(w, http.StatusOK, toPromocodeResponse(pc))
}

func (s *Service) getPromocodeByValue(w http.ResponseWriter, r *http.Request) {
	pc, err := s.promos.GetByCode(r.Context(), mux.Vars(r)["value"])
	if err != nil {
		respondErr(w, http.StatusNotFound, "promocode not found")
		return
	}
	respondJSON(w, http.StatusOK, toPromocodeResponse(pc))
}

func (s *Service) updatePromocode(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(mux.Vars(r)["id"])
	if err != nil {
		respondErr(w, http.StatusBadRequest, "invalid promocode_id")
		return
	}
	var req struct {
		ServiceID    int     `json:"service_id"`
		Value        string  `json:"value"`
		PlanID       *int    `json:"plan_id"`
		Discount     int     `json:"discount"`
		MaxUses      int     `json:"max_uses"`
		DurationDays int     `json:"duration_days"`
		ExpiresAt    *string `json:"expires_at"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Value == "" {
		respondErr(w, http.StatusBadRequest, "value and service_id are required")
		return
	}
	pc, err := s.promos.GetByID(r.Context(), domain.PromocodeID(id))
	if err != nil {
		respondErr(w, http.StatusNotFound, "promocode not found")
		return
	}
	pc.ServiceID = req.ServiceID
	pc.Value = req.Value
	pc.PlanID = req.PlanID
	pc.Discount = req.Discount
	pc.MaxUses = req.MaxUses
	if req.DurationDays > 0 {
		pc.DurationDays = req.DurationDays
	}
	if req.ExpiresAt != nil {
		if t, err := time.Parse(time.RFC3339, *req.ExpiresAt); err == nil {
			pc.ExpiresAt = t
		}
	}
	if err := s.promos.Update(r.Context(), pc); err != nil {
		respondErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = s.promoCac.DeletePromocode(r.Context(), strconv.Itoa(id))
	respondJSON(w, http.StatusOK, map[string]any{"promocode_id": id, "updated": true})
}

func (s *Service) deletePromocode(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(mux.Vars(r)["id"])
	if err != nil {
		respondErr(w, http.StatusBadRequest, "invalid promocode_id")
		return
	}
	if err := s.promos.Delete(r.Context(), domain.PromocodeID(id)); err != nil {
		respondErr(w, http.StatusNotFound, "promocode not found")
		return
	}
	_ = s.promoCac.DeletePromocode(r.Context(), strconv.Itoa(id))
	w.WriteHeader(http.StatusNoContent)
}

// usePromocode — инкремент cur_uses с проверками (используется сагой subs-svc).
func (s *Service) usePromocode(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(mux.Vars(r)["id"])
	if err != nil {
		respondErr(w, http.StatusBadRequest, "invalid promocode_id")
		return
	}
	pc, err := s.promos.GetByID(r.Context(), domain.PromocodeID(id))
	if err != nil {
		respondErr(w, http.StatusNotFound, "promocode not found")
		return
	}
	if pc.Status != domain.PromocodeStatusActive {
		respondErr(w, http.StatusConflict, "promocode is not active")
		return
	}
	if time.Now().After(pc.ExpiresAt) {
		respondErr(w, http.StatusConflict, "promocode expired")
		return
	}
	if pc.CurUses >= pc.MaxUses {
		respondErr(w, http.StatusConflict, "promocode usage limit reached")
		return
	}
	if err := s.promos.IncrementUses(r.Context(), domain.PromocodeID(id)); err != nil {
		respondErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = s.promoCac.DeletePromocode(r.Context(), strconv.Itoa(id))
	respondJSON(w, http.StatusOK, map[string]any{"promocode_id": id, "cur_uses": pc.CurUses + 1})
}

// HandleReferred — бизнес-обработка события user.referred: создаёт по одному
// реферальному промокоду для пригласившего и приглашённого (замена DB-триггера 009).
func (s *Service) HandleReferred(ctx context.Context, p events.ReferredPayload) error {
	for range 2 {
		svcID, value, discount, err := s.randomActiveServicePromo(ctx)
		if err != nil {
			return err
		}
		if _, err := s.promos.Create(ctx, domain.Promocode{
			ServiceID:    svcID,
			Value:        value,
			Discount:     discount,
			MaxUses:      1,
			Status:       domain.PromocodeStatusActive,
			DurationDays: 3,
			ExpiresAt:    time.Now().Add(30 * 24 * time.Hour),
		}); err != nil {
			return err
		}
	}
	return nil
}

// onReferred — HTTP-эндпоинт того же сценария (ручной replay для проверок).
func (s *Service) onReferred(w http.ResponseWriter, r *http.Request) {
	var req events.ReferredPayload
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondErr(w, http.StatusBadRequest, "invalid body")
		return
	}
	if err := s.HandleReferred(r.Context(), req); err != nil {
		respondErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"created": 2})
}

func (s *Service) randomActiveServicePromo(ctx context.Context) (int, string, int, error) {
	var svcID int
	if err := s.pool.QueryRow(ctx,
		`SELECT service_id FROM services ORDER BY RANDOM() LIMIT 1`).Scan(&svcID); err != nil {
		return 0, "", 0, err
	}
	value := "REF" + randomHex(7)
	discount := randomDiscount(65, 26)
	return svcID, value, discount, nil
}

func (s *Service) snapshot(w http.ResponseWriter, r *http.Request) {
	var out struct {
		ServicesCount   int `json:"services_count"`
		PlansCount      int `json:"plans_count"`
		PromocodesTotal int `json:"promocodes_total"`
		PromocodesUsed  int `json:"promocodes_used"`
	}
	if err := s.pool.QueryRow(r.Context(), `SELECT COUNT(*) FROM services`).Scan(&out.ServicesCount); err != nil {
		respondErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.pool.QueryRow(r.Context(), `SELECT COUNT(*) FROM subscription_plans`).Scan(&out.PlansCount); err != nil {
		respondErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.pool.QueryRow(r.Context(), `SELECT COUNT(*), COALESCE(SUM(cur_uses),0) FROM promocodes`).Scan(&out.PromocodesTotal, &out.PromocodesUsed); err != nil {
		respondErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondJSON(w, http.StatusOK, out)
}

// ---------- helpers ----------

func isForeignKeyViolation(err error) bool {
	var pgErr interface{ SQLState() string }
	if errors.As(err, &pgErr) {
		return pgErr.SQLState() == "23503"
	}
	return false
}

func respondJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func respondErr(w http.ResponseWriter, status int, msg string) {
	respondJSON(w, status, map[string]string{"message": msg})
}
