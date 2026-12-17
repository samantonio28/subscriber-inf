package usecase

import (
	"context"

	"github.com/samantonio28/subscriber-inf/internal/domain"
	"github.com/samantonio28/subscriber-inf/internal/logger"
)

type UpdateSubUC struct {
	subR   domain.SubscriptionRepository
	logger logger.Logger
}

func NewUpdateSubUC(subR domain.SubscriptionRepository, logger logger.Logger) (*UpdateSubUC, error) {
	if subR == nil {
		return nil, domain.ErrInvalidSubRepo
	}
	if logger == nil {
		return nil, domain.ErrInvalidLogger
	}
	return &UpdateSubUC{subR: subR, logger: logger}, nil
}

func (u *UpdateSubUC) UpdateSub(ctx context.Context, subID int, input SubscriptionDTO) error {
	u.logger.Info("Updating subscription", subID)
	subToCheck, err := u.subR.Sub(ctx, domain.SubID(subID))
	if err != nil {
		u.logger.Error("not exists:", subID, err)
		return err
	}
	if input.StartDate.IsZero() {
		input.StartDate = subToCheck.StartDate
	}
	if input.ServiceName == " " {
		input.ServiceName = subToCheck.ServiceName
	}
	s, err := DTOToSub(input)
	if err != nil {
		u.logger.Error("invalid input:", input, err)
		return err
	}
	s.SubID = domain.SubID(subID)
	err = u.subR.UpdateSub(ctx, s)
	if err != nil {
		u.logger.Error("error updating subscription:", subID, err)
		return err
	}
	u.logger.Info("subscription updated:", subID)
	return nil
}
