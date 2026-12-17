package usecase

import (
	"context"
	"strings"

	"github.com/samantonio28/subscriber-inf/internal/domain"
	"github.com/samantonio28/subscriber-inf/internal/logger"
)

type SubscriptionPlanFilter struct {
	ServiceID       *int
	NameContains    *string
	PriceMin        *int
	PriceMax        *int
	DurationDaysMin *int
	DurationDaysMax *int
}

type GetFilteredSubscriptionPlansUC struct {
	planRepo domain.SubscriptionPlanRepository
	logger   logger.Logger
}

func NewGetFilteredSubscriptionPlansUC(planRepo domain.SubscriptionPlanRepository, logger logger.Logger) (*GetFilteredSubscriptionPlansUC, error) {
	if planRepo == nil {
		return nil, domain.ErrInvalidSubRepo
	}
	if logger == nil {
		return nil, domain.ErrInvalidLogger
	}
	return &GetFilteredSubscriptionPlansUC{planRepo: planRepo, logger: logger}, nil
}

func (uc *GetFilteredSubscriptionPlansUC) GetFiltered(ctx context.Context, filter SubscriptionPlanFilter) ([]SubscriptionPlanDTO, error) {
	// Получить все планы
	all, err := uc.planRepo.GetAll(ctx)
	if err != nil {
		uc.logger.WithFields(map[string]any{"error": err})
		return nil, err
	}

	// Применить фильтры: предикаты «план проходит» вынесены в matchers (ЛР №7)
	var filtered []domain.SubscriptionPlan
	for _, plan := range all {
		if filter.matches(plan) {
			filtered = append(filtered, plan)
		}
	}

	// Преобразовать в DTO
	result := make([]SubscriptionPlanDTO, len(filtered))
	for i, plan := range filtered {
		result[i] = SubscriptionPlanToDTO(plan)
	}
	return result, nil
}

// matches возвращает true, если план проходит все активные фильтры (ЛР №7).
func (f SubscriptionPlanFilter) matches(plan domain.SubscriptionPlan) bool {
	for _, m := range f.matchers() {
		if !m(plan) {
			return false
		}
	}
	return true
}

func (f SubscriptionPlanFilter) matchers() []func(domain.SubscriptionPlan) bool {
	return []func(domain.SubscriptionPlan) bool{
		f.matchService,
		f.matchNameContains,
		f.matchPriceMin,
		f.matchPriceMax,
		f.matchDurationMin,
		f.matchDurationMax,
	}
}

func (f SubscriptionPlanFilter) matchService(plan domain.SubscriptionPlan) bool {
	return f.ServiceID == nil || plan.ServiceID == *f.ServiceID
}

func (f SubscriptionPlanFilter) matchNameContains(plan domain.SubscriptionPlan) bool {
	return f.NameContains == nil ||
		strings.Contains(strings.ToLower(plan.Name), strings.ToLower(*f.NameContains))
}

func (f SubscriptionPlanFilter) matchPriceMin(plan domain.SubscriptionPlan) bool {
	return f.PriceMin == nil || plan.Price >= *f.PriceMin
}

func (f SubscriptionPlanFilter) matchPriceMax(plan domain.SubscriptionPlan) bool {
	return f.PriceMax == nil || plan.Price <= *f.PriceMax
}

func (f SubscriptionPlanFilter) matchDurationMin(plan domain.SubscriptionPlan) bool {
	return f.DurationDaysMin == nil || plan.DurationDays >= *f.DurationDaysMin
}

func (f SubscriptionPlanFilter) matchDurationMax(plan domain.SubscriptionPlan) bool {
	return f.DurationDaysMax == nil || plan.DurationDays <= *f.DurationDaysMax
}
