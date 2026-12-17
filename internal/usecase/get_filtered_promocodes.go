package usecase

import (
	"context"
	"strings"
	"time"

	"github.com/samantonio28/subscriber-inf/internal/domain"
	"github.com/samantonio28/subscriber-inf/internal/logger"
)

type PromocodeFilter struct {
	ServiceID     *int
	PlanID        *int
	SubID         *int
	Status        *domain.PromocodeStatus
	DiscountMin   *int
	DiscountMax   *int
	ExpiresBefore *time.Time
	ExpiresAfter  *time.Time
	CodeContains  *string
}

type GetFilteredPromocodesUC struct {
	promocodeRepo domain.PromocodeRepository
	logger        logger.Logger
}

func NewGetFilteredPromocodesUC(promocodeRepo domain.PromocodeRepository, logger logger.Logger) (*GetFilteredPromocodesUC, error) {
	if promocodeRepo == nil {
		return nil, domain.ErrInvalidSubRepo
	}
	if logger == nil {
		return nil, domain.ErrInvalidLogger
	}
	return &GetFilteredPromocodesUC{promocodeRepo: promocodeRepo, logger: logger}, nil
}

func (uc *GetFilteredPromocodesUC) GetFiltered(ctx context.Context, filter PromocodeFilter) ([]domain.Promocode, error) {
	// Получить все промокоды из репозитория
	all, err := uc.promocodeRepo.GetAll(ctx)
	if err != nil {
		uc.logger.WithFields(map[string]any{"error": err})
		return nil, err
	}

	// Применить фильтры: каждый фильтр — предикат «промокод проходит» (ЛР №7:
	// вынесено в matchers, чтобы CCN GetFiltered не росла с числом фильтров)
	var filtered []domain.Promocode
	for _, pc := range all {
		if filter.matches(pc) {
			filtered = append(filtered, pc)
		}
	}

	return filtered, nil
}

// matches возвращает true, если промокод проходит все активные фильтры.
// Предикаты написаны как «пропустить, если фильтр не задан ИЛИ совпадает» —
// это точная инверсия прежних условий continue.
func (f PromocodeFilter) matches(pc domain.Promocode) bool {
	for _, m := range f.matchers() {
		if !m(pc) {
			return false
		}
	}
	return true
}

func (f PromocodeFilter) matchers() []func(domain.Promocode) bool {
	return []func(domain.Promocode) bool{
		f.matchService,
		f.matchPlan,
		f.matchSub,
		f.matchStatus,
		f.matchDiscountMin,
		f.matchDiscountMax,
		f.matchExpiresBefore,
		f.matchExpiresAfter,
		f.matchCodeContains,
	}
}

func (f PromocodeFilter) matchService(pc domain.Promocode) bool {
	return f.ServiceID == nil || pc.ServiceID == *f.ServiceID
}

func (f PromocodeFilter) matchPlan(pc domain.Promocode) bool {
	return f.PlanID == nil || (pc.PlanID != nil && *pc.PlanID == *f.PlanID)
}

func (f PromocodeFilter) matchSub(pc domain.Promocode) bool {
	return f.SubID == nil || (pc.SubID != nil && *pc.SubID == *f.SubID)
}

func (f PromocodeFilter) matchStatus(pc domain.Promocode) bool {
	return f.Status == nil || pc.Status == *f.Status
}

func (f PromocodeFilter) matchDiscountMin(pc domain.Promocode) bool {
	return f.DiscountMin == nil || pc.Discount >= *f.DiscountMin
}

func (f PromocodeFilter) matchDiscountMax(pc domain.Promocode) bool {
	return f.DiscountMax == nil || pc.Discount <= *f.DiscountMax
}

func (f PromocodeFilter) matchExpiresBefore(pc domain.Promocode) bool {
	return f.ExpiresBefore == nil || (!pc.ExpiresAt.IsZero() && pc.ExpiresAt.Before(*f.ExpiresBefore))
}

func (f PromocodeFilter) matchExpiresAfter(pc domain.Promocode) bool {
	return f.ExpiresAfter == nil || (!pc.ExpiresAt.IsZero() && pc.ExpiresAt.After(*f.ExpiresAfter))
}

func (f PromocodeFilter) matchCodeContains(pc domain.Promocode) bool {
	return f.CodeContains == nil ||
		strings.Contains(strings.ToLower(pc.Value), strings.ToLower(*f.CodeContains))
}
