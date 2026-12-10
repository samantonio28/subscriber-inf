// Реализация v1 api.ServerInterface (doc.yaml, legacy /api/v1) поверх клиентов сервисов.
package gateway

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/oapi-codegen/runtime/types"
	api "github.com/samantonio28/subscriber-inf/internal/api"
)

// ---------- Users ----------

func (g *V1) PostUsers(w http.ResponseWriter, r *http.Request) {
	var req api.User
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	body := map[string]any{
		"email": req.Email, "password": req.Password, "user_name": req.UserName,
		"age": req.Age, "balance": req.Balance,
	}
	var out map[string]any
	if err := g.gw.Users.Do(r.Context(), http.MethodPost, "/internal/users", body, &out, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	respondJSON(w, http.StatusCreated, api.UserResponse{
		UserId:       uuidOf(out["user_id"]),
		Email:        strOf(out["email"]),
		UserName:     strOf(out["user_name"]),
		Age:          intOf(out["age"]),
		Balance:      intOf(out["balance"]),
		ReferralCode: strPtrOf(out["referral_code"]),
	})
}

// ---------- Favorites (users-svc) ----------

func (g *V1) PostFavorites(w http.ResponseWriter, r *http.Request) {
	var req api.FavoriteRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	body := map[string]any{"service_id": req.ServiceId}
	path := "/internal/users/" + req.UserId.String() + "/favorites"
	if err := g.gw.Users.Do(r.Context(), http.MethodPost, path, body, nil, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	respondJSON(w, http.StatusCreated, api.ApiResponse{Message: ptr("favorite added")})
}

func (g *V1) DeleteFavorites(w http.ResponseWriter, r *http.Request) {
	var req api.FavoriteRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	path := fmt.Sprintf("/internal/users/%s/favorites/%d", req.UserId.String(), req.ServiceId)
	if err := g.gw.Users.Do(r.Context(), http.MethodDelete, path, nil, nil, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (g *V1) GetFavoritesUserUserId(w http.ResponseWriter, r *http.Request, userId types.UUID) {
	var out []int
	if err := g.gw.Users.Do(r.Context(), http.MethodGet, "/internal/users/"+userId.String()+"/favorites", nil, &out, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	respondJSON(w, http.StatusOK, out)
}

func (g *V1) GetFavoritesServiceServiceId(w http.ResponseWriter, r *http.Request, serviceId int) {
	var out []string
	if err := g.gw.Users.Do(r.Context(), http.MethodGet, fmt.Sprintf("/internal/favorites/service/%d", serviceId), nil, &out, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	respondJSON(w, http.StatusOK, out)
}

// ---------- Promocodes ----------

func (g *V1) GetPromocodes(w http.ResponseWriter, r *http.Request, params api.GetPromocodesParams) {
	var out []map[string]any
	if err := g.gw.Catalog.Do(r.Context(), http.MethodGet, "/internal/promocodes", nil, &out, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	res := make([]api.Promocode, 0, len(out))
	for _, p := range out {
		pc := promoV1(p)
		if params.ServiceId != nil && intOf(p["service_id"]) != *params.ServiceId {
			continue
		}
		if params.PlanId != nil && intPtrOf(p["plan_id"]) == nil {
			continue
		}
		if params.Status != nil && strOf(p["status"]) != string(*params.Status) {
			continue
		}
		if params.DiscountMin != nil && intOf(p["discount"]) < *params.DiscountMin {
			continue
		}
		if params.DiscountMax != nil && intOf(p["discount"]) > *params.DiscountMax {
			continue
		}
		res = append(res, pc)
	}
	respondJSON(w, http.StatusOK, res)
}

func (g *V1) PostPromocodes(w http.ResponseWriter, r *http.Request) {
	var req api.Promocode
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Value == nil {
		respondErr(w, http.StatusBadRequest, "invalid json (value required)")
		return
	}
	body := map[string]any{
		"service_id": derefInt(req.ServiceId), "value": *req.Value,
		"discount": derefInt(req.Discount), "max_uses": derefInt(req.MaxUses),
		"duration_days": derefInt(req.DurationDays),
	}
	if req.PlanId != nil {
		body["plan_id"] = *req.PlanId
	}
	if req.ExpiresAt != nil {
		body["expires_at"] = req.ExpiresAt.Format(time.RFC3339)
	}
	var out map[string]any
	if err := g.gw.Catalog.Do(r.Context(), http.MethodPost, "/internal/promocodes", body, &out, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	respondJSON(w, http.StatusCreated, promoV1(out))
}

func (g *V1) GetPromocodesId(w http.ResponseWriter, r *http.Request, id int) {
	var out map[string]any
	if err := g.gw.Catalog.Do(r.Context(), http.MethodGet, fmt.Sprintf("/internal/promocodes/%d", id), nil, &out, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	respondJSON(w, http.StatusOK, promoV1(out))
}

func (g *V1) GetPromocodesCodeCode(w http.ResponseWriter, r *http.Request, code string) {
	var out map[string]any
	if err := g.gw.Catalog.Do(r.Context(), http.MethodGet, "/internal/promocodes/by-value/"+code, nil, &out, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	respondJSON(w, http.StatusOK, promoV1(out))
}

func (g *V1) PutPromocodesId(w http.ResponseWriter, r *http.Request, id int) {
	var req api.Promocode
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Value == nil {
		respondErr(w, http.StatusBadRequest, "invalid json (value required)")
		return
	}
	body := map[string]any{
		"service_id": derefInt(req.ServiceId), "value": *req.Value,
		"discount": derefInt(req.Discount), "max_uses": derefInt(req.MaxUses),
		"duration_days": derefInt(req.DurationDays),
	}
	if req.ExpiresAt != nil {
		body["expires_at"] = req.ExpiresAt.Format(time.RFC3339)
	}
	if err := g.gw.Catalog.Do(r.Context(), http.MethodPut, fmt.Sprintf("/internal/promocodes/%d", id), body, nil, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"promocode_id": id, "updated": true})
}

func (g *V1) DeletePromocodesId(w http.ResponseWriter, r *http.Request, id int) {
	if err := g.gw.Catalog.Do(r.Context(), http.MethodDelete, fmt.Sprintf("/internal/promocodes/%d", id), nil, nil, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func promoV1(m map[string]any) api.Promocode {
	pc := api.Promocode{
		PromocodeId:  intPtrOf(m["promocode_id"]),
		ServiceId:    intPtrOf(m["service_id"]),
		Value:        strPtrOf(m["value"]),
		PlanId:       intPtrOf(m["plan_id"]),
		Discount:     intPtrOf(m["discount"]),
		MaxUses:      intPtrOf(m["max_uses"]),
		CurUses:      intPtrOf(m["cur_uses"]),
		DurationDays: intPtrOf(m["duration_days"]),
		SubId:        nil, // catalog больше не связывает промокод с подпиской
	}
	if st := strOf(m["status"]); st != "" {
		status := api.PromocodeStatus(st)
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

// ---------- Subscription plans ----------

func (g *V1) GetSubscriptionPlans(w http.ResponseWriter, r *http.Request, params api.GetSubscriptionPlansParams) {
	var out []map[string]any
	if err := g.gw.Catalog.Do(r.Context(), http.MethodGet, "/internal/plans", nil, &out, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	res := make([]api.SubscriptionPlan, 0, len(out))
	for _, p := range out {
		plan := planV1(p)
		if params.ServiceId != nil && plan.ServiceId != nil && *plan.ServiceId != *params.ServiceId {
			continue
		}
		if params.PriceMin != nil && plan.Price != nil && *plan.Price < int64(*params.PriceMin) {
			continue
		}
		if params.PriceMax != nil && plan.Price != nil && *plan.Price > int64(*params.PriceMax) {
			continue
		}
		if params.NameContains != nil && plan.Name != nil && !contains(*plan.Name, *params.NameContains) {
			continue
		}
		res = append(res, plan)
	}
	respondJSON(w, http.StatusOK, res)
}

func (g *V1) PostSubscriptionPlans(w http.ResponseWriter, r *http.Request) {
	var req api.SubscriptionPlan
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Name == nil {
		respondErr(w, http.StatusBadRequest, "invalid json (name required)")
		return
	}
	body := map[string]any{
		"service_id": derefInt(req.ServiceId), "name": *req.Name,
		"duration_days": derefInt(req.DurationDays), "price": int(derefInt64(req.Price)),
	}
	var out map[string]any
	if err := g.gw.Catalog.Do(r.Context(), http.MethodPost, "/internal/plans", body, &out, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	respondJSON(w, http.StatusCreated, planV1(out))
}

func (g *V1) GetSubscriptionPlansId(w http.ResponseWriter, r *http.Request, id int) {
	var out map[string]any
	if err := g.gw.Catalog.Do(r.Context(), http.MethodGet, fmt.Sprintf("/internal/plans/%d", id), nil, &out, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	respondJSON(w, http.StatusOK, planV1(out))
}

func (g *V1) PutSubscriptionPlansId(w http.ResponseWriter, r *http.Request, id int) {
	var req api.SubscriptionPlan
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Name == nil {
		respondErr(w, http.StatusBadRequest, "invalid json (name required)")
		return
	}
	body := map[string]any{
		"service_id": derefInt(req.ServiceId), "name": *req.Name,
		"duration_days": derefInt(req.DurationDays), "price": int(derefInt64(req.Price)),
	}
	if err := g.gw.Catalog.Do(r.Context(), http.MethodPut, fmt.Sprintf("/internal/plans/%d", id), body, nil, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"plan_id": id, "updated": true})
}

func (g *V1) DeleteSubscriptionPlansId(w http.ResponseWriter, r *http.Request, id int) {
	if err := g.gw.Catalog.Do(r.Context(), http.MethodDelete, fmt.Sprintf("/internal/plans/%d", id), nil, nil, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func planV1(m map[string]any) api.SubscriptionPlan {
	return api.SubscriptionPlan{
		PlanId:       intPtrOf(m["plan_id"]),
		ServiceId:    intPtrOf(m["service_id"]),
		Name:         strPtrOf(m["name"]),
		DurationDays: intPtrOf(m["duration_days"]),
		Price:        int64PtrOf(m["price"]),
	}
}

// ---------- Subscriptions ----------

func (g *V1) GetSubscriptions(w http.ResponseWriter, r *http.Request, params api.GetSubscriptionsParams) {
	var out []map[string]any
	if err := g.gw.Subs.Do(r.Context(), http.MethodGet, "/internal/subs?user_id="+params.Uuid.String(), nil, &out, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	res := make([]api.Subscription, 0, len(out))
	for _, s := range out {
		res = append(res, subV1(s))
	}
	respondJSON(w, http.StatusOK, res)
}

func (g *V1) GetSubscriptionsId(w http.ResponseWriter, r *http.Request, id int) {
	var out map[string]any
	if err := g.gw.Subs.Do(r.Context(), http.MethodGet, fmt.Sprintf("/internal/subs/%d", id), nil, &out, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	respondJSON(w, http.StatusOK, subV1(out))
}

// PostSubscriptions — v1 создание: если задан plan_id — покупка (сага).
func (g *V1) PostSubscriptions(w http.ResponseWriter, r *http.Request) {
	var req map[string]any
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	userID := strOf(req["user_id"])
	planID := intOf(req["plan_id"])
	if userID == "" || planID == 0 {
		respondErr(w, http.StatusBadRequest, "user_id and plan_id are required")
		return
	}
	start := time.Now()
	if sd := strOf(req["start_date"]); sd != "" {
		if t, err := time.Parse("01-2006", sd); err == nil {
			start = t
		}
	}
	body := map[string]any{
		"user_id": userID, "plan_id": planID,
		"start_date": start.Format("2006-01-02"), "idempotency_key": uuid.NewString(),
	}
	var out map[string]any
	if err := g.gw.Subs.Do(r.Context(), http.MethodPost, "/internal/subs/purchase", body, &out, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	respondJSON(w, http.StatusCreated, subV1(out))
}

// PostSubscriptionsPurchase — legacy purchase: используем сагу subs-svc.
func (g *V1) PostSubscriptionsPurchase(w http.ResponseWriter, r *http.Request) {
	var req api.PurchaseSubscriptionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	body := map[string]any{
		"user_id": req.UserId.String(), "plan_id": req.PlanId,
		"start_date": time.Now().Format("2006-01-02"), "idempotency_key": uuid.NewString(),
	}
	var out map[string]any
	if err := g.gw.Subs.Do(r.Context(), http.MethodPost, "/internal/subs/purchase", body, &out, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	respondJSON(w, http.StatusCreated, subV1(out))
}

func (g *V1) PutSubscriptionsId(w http.ResponseWriter, r *http.Request, id int) {
	var req map[string]any
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	body := map[string]any{}
	if v := intPtrOf(req["plan_id"]); v != nil {
		body["plan_id"] = *v
	}
	if v := intPtrOf(req["price"]); v != nil {
		body["price"] = *v
	}
	if sd := strOf(req["start_date"]); sd != "" {
		if t, err := time.Parse("01-2006", sd); err == nil && t.Day() == 1 {
			body["start_date"] = t.Format("2006-01-02")
		}
	}
	if ed := strOf(req["end_date"]); ed != "" {
		if t, err := time.Parse("01-2006", ed); err == nil && t.Day() == 1 {
			body["end_date"] = t.Format("2006-01-02")
		}
	}
	var out map[string]any
	if err := g.gw.Subs.Do(r.Context(), http.MethodPut, fmt.Sprintf("/internal/subs/%d", id), body, &out, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	respondJSON(w, http.StatusOK, subV1(out))
}

func (g *V1) DeleteSubscriptionsId(w http.ResponseWriter, r *http.Request, id int) {
	if err := g.gw.Subs.Do(r.Context(), http.MethodDelete, fmt.Sprintf("/internal/subs/%d", id), nil, nil, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// PostSubscriptionsIdApplyPromocode — cross-service применение промокода.
func (g *V1) PostSubscriptionsIdApplyPromocode(w http.ResponseWriter, r *http.Request, id int) {
	var req api.PostSubscriptionsIdApplyPromocodeJSONBody
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Promocode == "" {
		respondErr(w, http.StatusBadRequest, "invalid json (promocode required)")
		return
	}
	body := map[string]any{"promocode": req.Promocode}
	var out map[string]any
	if err := g.gw.Subs.Do(r.Context(), http.MethodPatch, fmt.Sprintf("/internal/subs/%d", id), body, &out, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{
		"sub_id":        intOf(out["sub_id"]),
		"service_name":  strOf(out["service_name"]),
		"price":         intOf(out["price"]),
		"sub_type":      strOf(out["sub_type"]),
		"promocode":     req.Promocode,
	})
}

func subV1(m map[string]any) api.Subscription {
	subType := api.SubscriptionType(strOf(m["sub_type"]))
	return api.Subscription{
		UserId:      uuidOf(m["user_id"]),
		ServiceName: strOf(m["service_name"]),
		Price:       int64Of(m["price"]),
		SubType:     &subType,
		StartDate:   monthFromInternal(strOf(m["start_date"])),
		EndDate:     monthPtr(m["end_date"]),
	}
}

// ---------- Total costs (v1: POST с телом-фильтром) ----------

func (g *V1) PostTotalCosts(w http.ResponseWriter, r *http.Request) {
	var req api.PostTotalCostsJSONRequestBody
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.Filter.UserId == nil {
		respondErr(w, http.StatusBadRequest, "filter.user_id is required")
		return
	}
	// start_date в v1-теле нет — берём начало текущего года.
	now := time.Now()
	start := time.Date(now.Year(), 1, 1, 0, 0, 0, 0, now.Location()).Format("2006-01-02")
	q := fmt.Sprintf("/internal/subs/total-costs?user_id=%s&start_date=%s", req.Filter.UserId.String(), start)
	if req.EndDate != nil && *req.EndDate != "" {
		end, err := monthToInternal(*req.EndDate)
		if err != nil {
			respondErr(w, http.StatusBadRequest, err.Error())
			return
		}
		q += "&end_date=" + end
	}
	if req.Filter.ServiceName != "" {
		q += "&service_name=" + req.Filter.ServiceName
	}
	if req.Filter.SubType != nil {
		q += "&sub_type=" + string(*req.Filter.SubType)
	}
	var out struct {
		Total         int              `json:"total"`
		Subscriptions []map[string]any `json:"subscriptions"`
	}
	if err := g.gw.Subs.Do(r.Context(), http.MethodGet, q, nil, &out, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	res := make([]api.SubscriptionDetail, 0, len(out.Subscriptions))
	for _, s := range out.Subscriptions {
		res = append(res, subDetailV1(s))
	}
	respondJSON(w, http.StatusOK, map[string]any{
		"total_sum":     out.Total,
		"subscriptions": res,
	})
}

func subDetailV1(m map[string]any) api.SubscriptionDetail {
	subType := api.SubscriptionType(strOf(m["sub_type"]))
	return api.SubscriptionDetail{
		SubId:       int64Of(m["sub_id"]),
		UserId:      uuidOf(m["user_id"]),
		ServiceName: strOf(m["service_name"]),
		Price:       int64Of(m["price"]),
		SubType:     subType,
		StartDate:   monthFromInternal(strOf(m["start_date"])),
		EndDate:     monthPtr(m["end_date"]),
	}
}

// ---------- Stats ----------

func (g *V1) GetStatsOverview(w http.ResponseWriter, r *http.Request) {
	g.GetStatsOverviewV2Shared(w, r)
}

// GetStatsOverviewV2Shared — общая логика stats для v1/v2.
func (g *V1) GetStatsOverviewV2Shared(w http.ResponseWriter, r *http.Request) {
	var out map[string]any
	if err := g.gw.Stats.Do(r.Context(), http.MethodGet, "/internal/stats/overview", nil, &out, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	respondJSON(w, http.StatusOK, out)
}

// ---------- низкоуровневые конвертеры ----------

func derefInt(v *int) int {
	if v == nil {
		return 0
	}
	return *v
}

func derefInt64(v *int64) int64 {
	if v == nil {
		return 0
	}
	return *v
}

func int64Of(v any) int64 {
	switch t := v.(type) {
	case float64:
		return int64(t)
	case int64:
		return t
	case int:
		return int64(t)
	}
	return 0
}

func int64PtrOf(v any) *int64 {
	if v == nil {
		return nil
	}
	i := int64Of(v)
	return &i
}


// GetUsersUserId — GET /users/{user_id} (v1).
func (g *V1) GetUsersUserId(w http.ResponseWriter, r *http.Request, userId types.UUID) {
	var out map[string]any
	if err := g.gw.Users.Do(r.Context(), http.MethodGet, "/internal/users/"+userId.String(), nil, &out, ""); err != nil {
		mapSvcErr(w, err)
		return
	}
	respondJSON(w, http.StatusOK, api.UserResponse{
		UserId:       uuidOf(out["user_id"]),
		Email:        strOf(out["email"]),
		UserName:     strOf(out["user_name"]),
		Age:          intOf(out["age"]),
		Balance:      intOf(out["balance"]),
		ReferralCode: strPtrOf(out["referral_code"]),
	})
}
