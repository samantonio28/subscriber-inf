// Реализация v2.ServerInterface (openapi.yaml, /api/v2) поверх клиентов сервисов.
package gateway

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/oapi-codegen/runtime/types"
	apiv2 "github.com/samantonio28/subscriber-inf/internal/api/v2"
)

// ---------- Users ----------

func (g *Gateway) CreateUser(w http.ResponseWriter, r *http.Request) {
	var req apiv2.UserCreate
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondErr(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	body := map[string]any{
		"email": req.Email, "password": req.Password, "user_name": req.UserName,
		"age": req.Age, "balance": req.Balance,
	}
	var out map[string]any
	if err := g.Users.Do(r.Context(), http.MethodPost, "/internal/users", body, &out, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	respondJSON(w, http.StatusCreated, apiv2.UserResponse{
		UserId:       uuidOf(out["user_id"]),
		Email:        types.Email(strOf(out["email"])),
		UserName:     strOf(out["user_name"]),
		Age:          intOf(out["age"]),
		Balance:      intOf(out["balance"]),
		ReferralCode: strPtrOf(out["referral_code"]),
	})
}

func (g *Gateway) GetUserById(w http.ResponseWriter, r *http.Request, userId apiv2.UserId) {
	var out map[string]any
	if err := g.Users.Do(r.Context(), http.MethodGet, "/internal/users/"+userId.String(), nil, &out, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	respondJSON(w, http.StatusOK, apiv2.UserResponse{
		UserId:       uuidOf(out["user_id"]),
		Email:        types.Email(strOf(out["email"])),
		UserName:     strOf(out["user_name"]),
		Age:          intOf(out["age"]),
		Balance:      intOf(out["balance"]),
		ReferralCode: strPtrOf(out["referral_code"]),
	})
}

// ---------- Services ----------

func (g *Gateway) ListServices(w http.ResponseWriter, r *http.Request) {
	var out []map[string]any
	if err := g.Catalog.Do(r.Context(), http.MethodGet, "/internal/services", nil, &out, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	res := make([]apiv2.Service, 0, len(out))
	for _, s := range out {
		res = append(res, serviceV2(s))
	}
	respondJSON(w, http.StatusOK, res)
}

func (g *Gateway) CreateService(w http.ResponseWriter, r *http.Request) {
	var req apiv2.ServiceCreate
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondErr(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	body := map[string]any{"service_name": req.ServiceName, "users_count": req.UsersCount, "has_promocodes": req.HasPromocodes}
	var out map[string]any
	if err := g.Catalog.Do(r.Context(), http.MethodPost, "/internal/services", body, &out, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	respondJSON(w, http.StatusCreated, serviceV2(out))
}

func (g *Gateway) GetServiceById(w http.ResponseWriter, r *http.Request, serviceId apiv2.ServiceId) {
	var out map[string]any
	if err := g.Catalog.Do(r.Context(), http.MethodGet, fmt.Sprintf("/internal/services/%d", serviceId), nil, &out, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	respondJSON(w, http.StatusOK, serviceV2(out))
}

func (g *Gateway) UpdateService(w http.ResponseWriter, r *http.Request, serviceId apiv2.ServiceId) {
	var req apiv2.ServiceCreate
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondErr(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	body := map[string]any{"service_name": req.ServiceName, "users_count": req.UsersCount, "has_promocodes": req.HasPromocodes}
	if err := g.Catalog.Do(r.Context(), http.MethodPut, fmt.Sprintf("/internal/services/%d", serviceId), body, nil, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	respondJSON(w, http.StatusOK, apiv2.Service{
		ServiceId: ptr(serviceId), ServiceName: req.ServiceName, UsersCount: req.UsersCount, HasPromocodes: req.HasPromocodes,
	})
}

func (g *Gateway) DeleteService(w http.ResponseWriter, r *http.Request, serviceId apiv2.ServiceId) {
	if err := g.Catalog.Do(r.Context(), http.MethodDelete, fmt.Sprintf("/internal/services/%d", serviceId), nil, nil, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func serviceV2(m map[string]any) apiv2.Service {
	return apiv2.Service{
		ServiceId:     intPtrOf(m["service_id"]),
		ServiceName:   strOf(m["service_name"]),
		UsersCount:    intPtrOf(m["users_count"]),
		HasPromocodes: boolPtrOf(m["has_promocodes"]),
	}
}

// ---------- Subscription plans ----------

func (g *Gateway) ListSubscriptionPlans(w http.ResponseWriter, r *http.Request, params apiv2.ListSubscriptionPlansParams) {
	var out []map[string]any
	if err := g.Catalog.Do(r.Context(), http.MethodGet, "/internal/plans", nil, &out, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	res := make([]apiv2.SubscriptionPlan, 0, len(out))
	for _, p := range out {
		plan := planV2(p)
		// Фильтры выполняются на gateway (контракт catalog не содержит их).
		if params.ServiceId != nil && plan.ServiceId != *params.ServiceId {
			continue
		}
		if params.PriceMin != nil && plan.Price < *params.PriceMin {
			continue
		}
		if params.PriceMax != nil && plan.Price > *params.PriceMax {
			continue
		}
		if params.NameContains != nil && !contains(plan.Name, *params.NameContains) {
			continue
		}
		res = append(res, plan)
	}
	respondJSON(w, http.StatusOK, res)
}

func (g *Gateway) CreateSubscriptionPlan(w http.ResponseWriter, r *http.Request) {
	var req apiv2.SubscriptionPlanCreate
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondErr(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	body := map[string]any{"service_id": req.ServiceId, "name": req.Name, "duration_days": req.DurationDays, "price": req.Price}
	var out map[string]any
	if err := g.Catalog.Do(r.Context(), http.MethodPost, "/internal/plans", body, &out, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	respondJSON(w, http.StatusCreated, planV2(out))
}

func (g *Gateway) GetSubscriptionPlanById(w http.ResponseWriter, r *http.Request, planId apiv2.PlanId) {
	var out map[string]any
	if err := g.Catalog.Do(r.Context(), http.MethodGet, fmt.Sprintf("/internal/plans/%d", planId), nil, &out, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	respondJSON(w, http.StatusOK, planV2(out))
}

func (g *Gateway) UpdateSubscriptionPlan(w http.ResponseWriter, r *http.Request, planId apiv2.PlanId) {
	var req apiv2.SubscriptionPlanCreate
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondErr(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	body := map[string]any{"service_id": req.ServiceId, "name": req.Name, "duration_days": req.DurationDays, "price": req.Price}
	if err := g.Catalog.Do(r.Context(), http.MethodPut, fmt.Sprintf("/internal/plans/%d", planId), body, nil, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	respondJSON(w, http.StatusOK, apiv2.SubscriptionPlan{
		PlanId: ptr(planId), ServiceId: req.ServiceId, Name: req.Name, DurationDays: req.DurationDays, Price: req.Price,
	})
}

func (g *Gateway) PatchSubscriptionPlan(w http.ResponseWriter, r *http.Request, planId apiv2.PlanId) {
	var req apiv2.SubscriptionPlanPatch
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondErr(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	// PATCH = прочитать текущий + слить поля + PUT (частичного обновления в catalog нет).
	var cur map[string]any
	if err := g.Catalog.Do(r.Context(), http.MethodGet, fmt.Sprintf("/internal/plans/%d", planId), nil, &cur, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	body := map[string]any{
		"service_id": intOf(cur["service_id"]), "name": strOf(cur["name"]),
		"duration_days": intOf(cur["duration_days"]), "price": intOf(cur["price"]),
	}
	if req.Name != nil {
		body["name"] = *req.Name
	}
	if req.Price != nil {
		body["price"] = *req.Price
	}
	if req.DurationDays != nil {
		body["duration_days"] = *req.DurationDays
	}
	if err := g.Catalog.Do(r.Context(), http.MethodPut, fmt.Sprintf("/internal/plans/%d", planId), body, nil, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	var out map[string]any
	if err := g.Catalog.Do(r.Context(), http.MethodGet, fmt.Sprintf("/internal/plans/%d", planId), nil, &out, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	respondJSON(w, http.StatusOK, planV2(out))
}

func (g *Gateway) DeleteSubscriptionPlan(w http.ResponseWriter, r *http.Request, planId apiv2.PlanId) {
	if err := g.Catalog.Do(r.Context(), http.MethodDelete, fmt.Sprintf("/internal/plans/%d", planId), nil, nil, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func planV2(m map[string]any) apiv2.SubscriptionPlan {
	return apiv2.SubscriptionPlan{
		PlanId: intPtrOf(m["plan_id"]), ServiceId: intOf(m["service_id"]),
		Name: strOf(m["name"]), DurationDays: intOf(m["duration_days"]), Price: intOf(m["price"]),
	}
}

// ---------- Subscriptions ----------

func (g *Gateway) ListSubscriptions(w http.ResponseWriter, r *http.Request, params apiv2.ListSubscriptionsParams) {
	var out []map[string]any
	if err := g.Subs.Do(r.Context(), http.MethodGet, "/internal/subs?user_id="+params.UserId.String(), nil, &out, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	res := make([]apiv2.Subscription, 0, len(out))
	for _, s := range out {
		res = append(res, subV2(s))
	}
	respondJSON(w, http.StatusOK, res)
}

// CreateSubscription: plan_id задан — покупка по тарифу (сага subs-svc);
// без plan_id контракт не предполагает создание, отвечаем 400.
func (g *Gateway) CreateSubscription(w http.ResponseWriter, r *http.Request) {
	var req apiv2.SubscriptionCreate
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondErr(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	if req.PlanId == nil {
		respondErr(w, http.StatusBadRequest, "plan_id is required for purchase")
		return
	}
	start, err := monthToInternal(req.StartDate)
	if err != nil {
		respondErr(w, http.StatusBadRequest, err.Error())
		return
	}
	body := map[string]any{
		"user_id": req.UserId.String(), "plan_id": *req.PlanId,
		"start_date": start, "idempotency_key": uuid.NewString(),
	}
	var out map[string]any
	if err := g.Subs.Do(r.Context(), http.MethodPost, "/internal/subs/purchase", body, &out, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	respondJSON(w, http.StatusCreated, subV2(out))
}

func (g *Gateway) GetSubscriptionById(w http.ResponseWriter, r *http.Request, subId apiv2.SubId) {
	var out map[string]any
	if err := g.Subs.Do(r.Context(), http.MethodGet, fmt.Sprintf("/internal/subs/%d", subId), nil, &out, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	respondJSON(w, http.StatusOK, subV2(out))
}

func (g *Gateway) UpdateSubscription(w http.ResponseWriter, r *http.Request, subId apiv2.SubId) {
	var req apiv2.SubscriptionUpdate
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondErr(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	body := map[string]any{}
	if start, err := monthToInternal(req.StartDate); err == nil {
		body["start_date"] = start
	}
	if req.EndDate != nil {
		end, err := monthToInternal(*req.EndDate)
		if err != nil {
			respondErr(w, http.StatusBadRequest, err.Error())
			return
		}
		body["end_date"] = end
	}
	if req.PlanId != nil {
		body["plan_id"] = *req.PlanId
	}
	if req.Price != nil {
		body["price"] = *req.Price
	}
	if req.SubType != nil {
		body["sub_type"] = string(*req.SubType)
	}
	var out map[string]any
	if err := g.Subs.Do(r.Context(), http.MethodPut, fmt.Sprintf("/internal/subs/%d", subId), body, &out, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	respondJSON(w, http.StatusOK, subV2(out))
}

func (g *Gateway) PatchSubscription(w http.ResponseWriter, r *http.Request, subId apiv2.SubId) {
	var req apiv2.SubscriptionPatch
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondErr(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	body := map[string]any{}
	if req.Promocode != nil {
		body["promocode"] = *req.Promocode
	}
	if req.Price != nil {
		body["price"] = *req.Price
	}
	if req.StartDate != nil {
		start, err := monthToInternal(*req.StartDate)
		if err != nil {
			respondErr(w, http.StatusBadRequest, err.Error())
			return
		}
		body["start_date"] = start
	}
	if req.EndDate != nil {
		end, err := monthToInternal(*req.EndDate)
		if err != nil {
			respondErr(w, http.StatusBadRequest, err.Error())
			return
		}
		body["end_date"] = end
	}
	if req.SubType != nil {
		body["sub_type"] = string(*req.SubType)
	}
	var out map[string]any
	if err := g.Subs.Do(r.Context(), http.MethodPatch, fmt.Sprintf("/internal/subs/%d", subId), body, &out, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	respondJSON(w, http.StatusOK, subV2(out))
}

func (g *Gateway) DeleteSubscription(w http.ResponseWriter, r *http.Request, subId apiv2.SubId) {
	if err := g.Subs.Do(r.Context(), http.MethodDelete, fmt.Sprintf("/internal/subs/%d", subId), nil, nil, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func subV2(m map[string]any) apiv2.Subscription {
	return apiv2.Subscription{
		SubId:       intOf(m["sub_id"]),
		UserId:      uuidOf(m["user_id"]),
		PlanId:      intOf(m["plan_id"]),
		PromocodeId: intPtrOf(m["promocode_id"]),
		Price:       intOf(m["price"]),
		SubType:     apiv2.SubscriptionType(strOf(m["sub_type"])),
		StartDate:   monthFromInternal(strOf(m["start_date"])),
		EndDate:     monthPtr(m["end_date"]),
		ServiceName: strPtrOf(m["service_name"]),
	}
}

// ---------- Promocodes ----------

func (g *Gateway) ListPromocodes(w http.ResponseWriter, r *http.Request, params apiv2.ListPromocodesParams) {
	var out []map[string]any
	if err := g.Catalog.Do(r.Context(), http.MethodGet, "/internal/promocodes", nil, &out, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	res := make([]apiv2.Promocode, 0, len(out))
	for _, p := range out {
		pc := promoV2(p)
		if params.ServiceId != nil && pc.ServiceId != *params.ServiceId {
			continue
		}
		if params.Code != nil && pc.Value != *params.Code {
			continue
		}
		if params.Status != nil && (pc.Status == nil || string(*pc.Status) != string(*params.Status)) {
			continue
		}
		if params.DiscountMin != nil && pc.Discount < *params.DiscountMin {
			continue
		}
		if params.DiscountMax != nil && pc.Discount > *params.DiscountMax {
			continue
		}
		res = append(res, pc)
	}
	respondJSON(w, http.StatusOK, res)
}

func (g *Gateway) CreatePromocode(w http.ResponseWriter, r *http.Request) {
	var req apiv2.PromocodeCreate
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondErr(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	body, err := promoBody(req.ServiceId, req.Value, req.PlanId, req.Discount, req.MaxUses, req.DurationDays, req.ExpiresAt)
	if err != nil {
		respondErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var out map[string]any
	if err := g.Catalog.Do(r.Context(), http.MethodPost, "/internal/promocodes", body, &out, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	respondJSON(w, http.StatusCreated, promoV2(out))
}

func (g *Gateway) GetPromocodeById(w http.ResponseWriter, r *http.Request, promocodeId apiv2.PromocodeId) {
	var out map[string]any
	if err := g.Catalog.Do(r.Context(), http.MethodGet, fmt.Sprintf("/internal/promocodes/%d", promocodeId), nil, &out, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	respondJSON(w, http.StatusOK, promoV2(out))
}

func (g *Gateway) UpdatePromocode(w http.ResponseWriter, r *http.Request, promocodeId apiv2.PromocodeId) {
	var req apiv2.PromocodeCreate
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondErr(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	body, err := promoBody(req.ServiceId, req.Value, req.PlanId, req.Discount, req.MaxUses, req.DurationDays, req.ExpiresAt)
	if err != nil {
		respondErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := g.Catalog.Do(r.Context(), http.MethodPut, fmt.Sprintf("/internal/promocodes/%d", promocodeId), body, nil, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"promocode_id": promocodeId, "updated": true})
}

func (g *Gateway) DeletePromocode(w http.ResponseWriter, r *http.Request, promocodeId apiv2.PromocodeId) {
	if err := g.Catalog.Do(r.Context(), http.MethodDelete, fmt.Sprintf("/internal/promocodes/%d", promocodeId), nil, nil, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func promoBody(serviceID int, value string, planID *int, discount, maxUses int, durationDays *int, expiresAt *time.Time) (map[string]any, error) {
	body := map[string]any{
		"service_id": serviceID, "value": value, "discount": discount, "max_uses": maxUses,
	}
	if planID != nil {
		body["plan_id"] = *planID
	}
	if durationDays != nil {
		body["duration_days"] = *durationDays
	}
	if expiresAt != nil {
		body["expires_at"] = expiresAt.Format(time.RFC3339)
	}
	return body, nil
}

func promoV2(m map[string]any) apiv2.Promocode {
	pc := apiv2.Promocode{
		PromocodeId:  intPtrOf(m["promocode_id"]),
		ServiceId:    intOf(m["service_id"]),
		Value:        strOf(m["value"]),
		PlanId:       intPtrOf(m["plan_id"]),
		Discount:     intOf(m["discount"]),
		MaxUses:      intOf(m["max_uses"]),
		CurUses:      intPtrOf(m["cur_uses"]),
		DurationDays: intPtrOf(m["duration_days"]),
	}
	if st := strOf(m["status"]); st != "" {
		status := apiv2.PromocodeStatus(st)
		pc.Status = &status
	}
	if ea := strOf(m["expires_at"]); ea != "" {
		if t, err := time.Parse(time.RFC3339, ea); err == nil {
			pc.ExpiresAt = &t
		}
	}
	if ca := strOf(m["created_at"]); ca != "" {
		if t, err := time.Parse(time.RFC3339, ca); err == nil {
			pc.CreatedAt = &t
		}
	}
	return pc
}

// ---------- Total costs ----------

func (g *Gateway) GetTotalCosts(w http.ResponseWriter, r *http.Request, params apiv2.GetTotalCostsParams) {
	start, err := monthToInternal(params.StartDate)
	if err != nil {
		respondErr(w, http.StatusBadRequest, err.Error())
		return
	}
	q := fmt.Sprintf("/internal/subs/total-costs?user_id=%s&start_date=%s", params.UserId.String(), start)
	if params.EndDate != nil && *params.EndDate != "" {
		end, err := monthToInternal(*params.EndDate)
		if err != nil {
			respondErr(w, http.StatusBadRequest, err.Error())
			return
		}
		q += "&end_date=" + end
	}
	var out struct {
		Total         int            `json:"total"`
		Subscriptions []map[string]any `json:"subscriptions"`
	}
	if err := g.Subs.Do(r.Context(), http.MethodGet, q, nil, &out, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	res := apiv2.TotalCosts{TotalSum: out.Total, Subscriptions: make([]apiv2.Subscription, 0, len(out.Subscriptions))}
	for _, s := range out.Subscriptions {
		res.Subscriptions = append(res.Subscriptions, subV2(s))
		res.SubIds = append(res.SubIds, intOf(s["sub_id"]))
	}
	respondJSON(w, http.StatusOK, res)
}

// ---------- Stats ----------

func (g *Gateway) GetStatsOverview(w http.ResponseWriter, r *http.Request) {
	var out map[string]any
	if err := g.Stats.Do(r.Context(), http.MethodGet, "/internal/stats/overview", nil, &out, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	res := apiv2.StatsOverview{
		TotalSubscriptions:  intPtrOf(out["total_subscriptions"]),
		ActiveSubscriptions: intPtrOf(out["active_subscriptions"]),
		TotalPromocodes:     intPtrOf(out["total_promocodes"]),
		ActivePromocodes:    intPtrOf(out["active_promocodes"]),
		TotalRevenue:        intPtrOf(out["total_revenue"]),
		MostPopularService:  strPtrOf(out["most_popular_service"]),
	}
	if v, ok := out["avg_subscription_price"].(float64); ok {
		f := float32(v)
		res.AvgSubscriptionPrice = &f
	}
	if raw, err := json.Marshal(out["service_stats"]); err == nil {
		var stats []map[string]any
		if json.Unmarshal(raw, &stats) == nil {
			list := make([]apiv2.ServiceStats, 0, len(stats))
			for _, st := range stats {
				item := apiv2.ServiceStats{
					ServiceName:        strPtrOf(st["service_name"]),
					TotalSubscriptions: intPtrOf(st["total_subscriptions"]),
					TotalRevenue:       intPtrOf(st["total_revenue"]),
				}
				if v, ok := st["avg_subscription_cost"].(float64); ok {
					f := float32(v)
					item.AvgSubscriptionCost = &f
				}
				list = append(list, item)
			}
			res.ServiceStats = &list
		}
	}
	respondJSON(w, http.StatusOK, res)
}

// ---------- низкоуровневые конвертеры map[string]any ----------

func strOf(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func intOf(v any) int {
	switch t := v.(type) {
	case float64:
		return int(t)
	case int:
		return t
	case json.Number:
		i, _ := t.Int64()
		return int(i)
	}
	return 0
}

func intPtrOf(v any) *int {
	if v == nil {
		return nil
	}
	i := intOf(v)
	return &i
}

func strPtrOf(v any) *string {
	if s, ok := v.(string); ok && s != "" {
		return &s
	}
	return nil
}

func boolPtrOf(v any) *bool {
	if b, ok := v.(bool); ok {
		return &b
	}
	return nil
}

func monthPtr(v any) *string {
	if s := strOf(v); s != "" {
		m := monthFromInternal(s)
		return &m
	}
	return nil
}

func uuidOf(v any) uuid.UUID {
	id, _ := uuid.Parse(strOf(v))
	return id
}

func contains(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
