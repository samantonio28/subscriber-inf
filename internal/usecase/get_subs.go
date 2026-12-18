package usecase

import (
	"context"

	"github.com/google/uuid"
	"github.com/samantonio28/subscriber-inf/internal/domain"
	"github.com/samantonio28/subscriber-inf/internal/logger"
	"github.com/samantonio28/subscriber-inf/internal/tracing"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

type GetSubsUC struct {
	subR   domain.SubscriptionRepository
	logger logger.Logger
}

func NewGetSubsUC(subR domain.SubscriptionRepository, logger logger.Logger) (*GetSubsUC, error) {
	if subR == nil {
		return nil, domain.ErrInvalidSubRepo
	}
	if logger == nil {
		return nil, domain.ErrInvalidLogger
	}
	return &GetSubsUC{subR: subR, logger: logger}, nil
}

func (u *GetSubsUC) SubsByUserID(ctx context.Context, userID uuid.UUID) ([]SubscriptionDTO, error) {
	// ЛР №6: дочерний спан юзкейса под спаном HTTP-запроса
	ctx, span := tracing.StartSpan(ctx, "usecase.get_subs.SubsByUserID",
		trace.WithAttributes(attribute.String("user_id", userID.String())))
	defer func() { tracing.EndSpan(span, nil) }()

	u.logger.Info("getting subscriptions by user id", "user_id", userID)
	subs, err := u.subR.UserSubs(ctx, userID)
	if err != nil {
		u.logger.Error("error getting subscriptions by user id", "user_id", userID, "error", err)
		tracing.EndSpan(span, err)
		return nil, err
	}

	dto := make([]SubscriptionDTO, 0, len(subs))
	for _, s := range subs {
		dto = append(dto, SubToDTO(s))
	}
	u.logger.Info("got subscriptions by user id", "user_id", userID, "count", len(dto))
	return dto, nil
}
