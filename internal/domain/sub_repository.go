package domain

import (
	"context"

	"github.com/google/uuid"
)

type SubscriptionRepository interface {
	Sub(ctx context.Context, subID SubID) (Subscription, error)
	UserSubs(ctx context.Context, userID uuid.UUID) ([]Subscription, error)
	StoreSub(ctx context.Context, sub Subscription) (SubID, error)
	UpdateSub(ctx context.Context, sub Subscription) error
	DeleteSub(ctx context.Context, subID SubID) error
	SubsTotalCosts(ctx context.Context, filter SubsFilter) (int, []Subscription, error)
}
