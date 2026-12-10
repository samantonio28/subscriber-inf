package usecase

import (
	"context"
	"fmt"
	"strconv"

	"github.com/google/uuid"
	"github.com/samantonio28/subscriber-inf/internal/domain"
	"github.com/samantonio28/subscriber-inf/internal/logger"
)

// VerifyAuthCodeUC — второй фактор аутентификации: подтверждение входа
// одноразовым кодом, отправленным на email. Код в Redis хранится как хэш
// (SHA-256). 3 неверных кода подряд → бан аккаунта (BanDuration).
type VerifyAuthCodeUC struct {
	cache  domain.AuthCache
	logger logger.Logger
}

func NewVerifyAuthCodeUC(cache domain.AuthCache, logger logger.Logger) (*VerifyAuthCodeUC, error) {
	if cache == nil {
		return nil, domain.ErrInvalidCache
	}
	if logger == nil {
		return nil, domain.ErrInvalidLogger
	}
	return &VerifyAuthCodeUC{cache: cache, logger: logger}, nil
}

type VerifyCodeDTO struct {
	UserID uuid.UUID
	Code   string
}

// Verify сверяет код из запроса с кодом, сохранённым в Redis при входе.
// Верные коды одноразовые: после подтверждения код удаляется.
func (u *VerifyAuthCodeUC) Verify(ctx context.Context, dto VerifyCodeDTO) error {
	if dto.Code == "" {
		return fmt.Errorf("%w: code is required", domain.ErrInvalidInput)
	}

	locked, err := u.cache.Exists(ctx, domain.AuthLockKey(dto.UserID))
	if err != nil {
		return fmt.Errorf("check lock state: %w", err)
	}
	if locked {
		return domain.ErrAccountLocked
	}

	storedHash, err := u.cache.Get(ctx, domain.AuthCodeKey(dto.UserID))
	if err != nil {
		u.logger.Info("verify: no active code", "user_id", dto.UserID)
		return domain.ErrInvalidCode
	}
	// Сравниваются хэши: в Redis лежит SHA-256 кода, введённый хэшируется
	// и сравнивается constant-time.
	if !domain.CheckAuthCode(storedHash, dto.Code) {
		return u.registerFailedVerify(ctx, dto.UserID)
	}
	// Код одноразовый: удаляем и сбрасываем счётчик неверных кодов.
	if err := u.cache.Delete(ctx, domain.AuthCodeKey(dto.UserID)); err != nil {
		u.logger.Warn("failed to delete used code", "error", err, "user_id", dto.UserID)
	}
	_ = u.cache.Delete(ctx, domain.AuthVerifyFailuresKey(dto.UserID))
	u.logger.Info("verify: second factor confirmed", "user_id", dto.UserID)
	return nil
}

// registerFailedVerify инкрементирует счётчик неверных кодов 2FA; на 3-м
// аккаунт банится на BanDuration (требование ЛР №5: на втором факторе — бан).
func (u *VerifyAuthCodeUC) registerFailedVerify(ctx context.Context, userID uuid.UUID) error {
	failures := 0
	if raw, err := u.cache.Get(ctx, domain.AuthVerifyFailuresKey(userID)); err == nil {
		if n, parseErr := strconv.Atoi(raw); parseErr == nil {
			failures = n
		}
	}
	failures++
	if failures >= domain.VerifyBanAfterFailures {
		if err := u.cache.Set(ctx, domain.AuthLockKey(userID), "1", domain.BanDuration); err != nil {
			u.logger.Error("failed to ban account", "error", err, "user_id", userID)
			return fmt.Errorf("ban account: %w", err)
		}
		_ = u.cache.Delete(ctx, domain.AuthVerifyFailuresKey(userID))
		_ = u.cache.Delete(ctx, domain.AuthCodeKey(userID))
		u.logger.Warn("account banned after too many wrong 2FA codes", "user_id", userID, "attempts", failures)
		return domain.ErrAccountLocked
	}
	if err := u.cache.Set(ctx, domain.AuthVerifyFailuresKey(userID), strconv.Itoa(failures), domain.FailuresTTL); err != nil {
		u.logger.Error("failed to store verify failures counter", "error", err, "user_id", userID)
	}
	u.logger.Info("verify: wrong code", "user_id", userID, "attempt", failures)
	return domain.ErrInvalidCode
}
