// Package statssvc — сервис «Статистика»: read model в Redis.
// Источники: (1) bootstrap-снапшоты users/catalog/subs при промахе кэша,
// (2) инвалидация кэша событиями subscription.* из RabbitMQ.
// БД не имеет — состояние в Redis + данные соседей по их /internal/stats/snapshot.
package statssvc

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/gorilla/mux"
	"github.com/samantonio28/subscriber-inf/internal/events"
	"github.com/samantonio28/subscriber-inf/internal/logger"
	"github.com/samantonio28/subscriber-inf/internal/redis"
	"github.com/samantonio28/subscriber-inf/internal/svcclient"
)

const (
	cacheKey    = "stats:overview"
	cacheTTL    = 30 * time.Second
)

type Service struct {
	redis    *redis.Client
	users    *svcclient.Client
	catalog  *svcclient.Client
	subs     *svcclient.Client
	log      logger.Logger
}

func New(redisClient *redis.Client, usersURL, catalogURL, subsURL string, log logger.Logger) *Service {
	return &Service{
		redis:   redisClient,
		users:   svcclient.New(usersURL),
		catalog: svcclient.New(catalogURL),
		subs:    svcclient.New(subsURL),
		log:     log,
	}
}

// Overview — формат, совместимый с внешним GET /api/v2/stats/overview
// (см. openapi.yaml StatsOverview и usecase.StatsOverviewOutput в монолите).
type Overview struct {
	TotalSubscriptions   int            `json:"total_subscriptions"`
	ActiveSubscriptions  int            `json:"active_subscriptions"`
	TotalPromocodes      int            `json:"total_promocodes"`
	ActivePromocodes     int            `json:"active_promocodes"`
	TotalRevenue         int            `json:"total_revenue"`
	AvgSubscriptionPrice float64        `json:"avg_subscription_price"`
	MostPopularService   string         `json:"most_popular_service"`
	ServiceStats         []ServiceStat  `json:"service_stats"`
	GeneratedAt          string         `json:"generated_at"`
	Source               string         `json:"source"` // cache | snapshot
}

type ServiceStat struct {
	ServiceName         string  `json:"service_name"`
	TotalSubscriptions  int     `json:"total_subscriptions"`
	TotalRevenue        int     `json:"total_revenue"`
	AvgSubscriptionCost float64 `json:"avg_subscription_cost"`
}

type subStat struct {
	ServiceName string `json:"service_name"`
	TotalSubs   int    `json:"total_subs"`
	ActiveSubs  int    `json:"active_subs"`
	Revenue     int    `json:"revenue"`
}

func (s *Service) Register(r *mux.Router) {
	r.HandleFunc("/internal/stats/overview", s.overview).Methods(http.MethodGet)
}

// overview — кэш в Redis; при промахе собираем снапшоты трёх сервисов.
func (s *Service) overview(w http.ResponseWriter, r *http.Request) {
	if cached, err := s.redis.Get(r.Context(), cacheKey); err == nil && cached != "" {
		var out Overview
		if json.Unmarshal([]byte(cached), &out) == nil {
			out.Source = "cache"
			respondJSON(w, http.StatusOK, out)
			return
		}
	}

	out, err := s.build(r.Context())
	if err != nil {
		respondErr(w, http.StatusInternalServerError, "failed to build stats: "+err.Error())
		return
	}
	if raw, err := json.Marshal(out); err == nil {
		_ = s.redis.Set(r.Context(), cacheKey, string(raw), cacheTTL)
	}
	out.Source = "snapshot"
	respondJSON(w, http.StatusOK, out)
}

func (s *Service) build(ctx context.Context) (*Overview, error) {
	var subStats []subStat
	if err := s.subs.Do(ctx, http.MethodGet, "/internal/stats/snapshot", nil, &subStats, ""); err != nil {
		return nil, err
	}
	var catSnap struct {
		ServicesCount   int `json:"services_count"`
		PromocodesTotal int `json:"promocodes_total"`
		PromocodesUsed  int `json:"promocodes_used"`
	}
	if err := s.catalog.Do(ctx, http.MethodGet, "/internal/stats/snapshot", nil, &catSnap, ""); err != nil {
		return nil, err
	}
	var usersSnap struct {
		UsersCount     int `json:"users_count"`
		ReferralsCount int `json:"referrals_count"`
	}
	if err := s.users.Do(ctx, http.MethodGet, "/internal/stats/snapshot", nil, &usersSnap, ""); err != nil {
		return nil, err
	}

	out := &Overview{ServiceStats: make([]ServiceStat, 0, len(subStats))}
	for _, st := range subStats {
		out.TotalSubscriptions += st.TotalSubs
		out.ActiveSubscriptions += st.ActiveSubs
		out.TotalRevenue += st.Revenue
		avg := 0.0
		if st.TotalSubs > 0 {
			avg = float64(st.Revenue) / float64(st.TotalSubs)
		}
		out.ServiceStats = append(out.ServiceStats, ServiceStat{
			ServiceName:         st.ServiceName,
			TotalSubscriptions:  st.TotalSubs,
			TotalRevenue:        st.Revenue,
			AvgSubscriptionCost: avg,
		})
		if st.TotalSubs > out.maxSubs() {
			out.MostPopularService = st.ServiceName
		}
	}
	if out.TotalSubscriptions > 0 {
		out.AvgSubscriptionPrice = float64(out.TotalRevenue) / float64(out.TotalSubscriptions)
	}
	out.TotalPromocodes = catSnap.PromocodesTotal
	out.ActivePromocodes = catSnap.PromocodesTotal - catSnap.PromocodesUsed
	out.GeneratedAt = time.Now().UTC().Format(time.RFC3339)
	return out, nil
}

// maxSubs — вспомогательно: максимум подписок в service_stats.
func (o *Overview) maxSubs() int {
	m := 0
	for _, ss := range o.ServiceStats {
		if ss.TotalSubscriptions > m {
			m = ss.TotalSubscriptions
		}
	}
	return m
}

// Invalidate — сброс кэша по событию (вызывается консюмером).
func (s *Service) Invalidate(ctx context.Context, ev events.Event) error {
	s.log.Info("stats cache invalidated by event " + ev.Type + " (" + ev.ID + ")")
	return s.redis.Delete(ctx, cacheKey)
}

func respondJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func respondErr(w http.ResponseWriter, status int, msg string) {
	respondJSON(w, status, map[string]string{"message": msg})
}

var _ = strconv.Itoa
