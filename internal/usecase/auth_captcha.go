package usecase

// CaptchaUC — выдача одноразовых капч (ЛР №5).
//
// С 5-й неверной попытки входа (CaptchaAfterFailures) каждая попытка требует
// капчу. Капча — простой арифметический вопрос: в Redis хранится ТОЛЬКО хэш
// ответа (SHA-256, TTL CaptchaTTL), капча одноразовая — расходуется при
// первой попытке входа с ней.
import (
	"context"
	"fmt"

	"github.com/samantonio28/subscriber-inf/internal/domain"
	"github.com/samantonio28/subscriber-inf/internal/logger"
)

type CaptchaUC struct {
	cache  domain.AuthCache
	logger logger.Logger
}

func NewCaptchaUC(cache domain.AuthCache, logger logger.Logger) (*CaptchaUC, error) {
	if cache == nil {
		return nil, domain.ErrInvalidCache
	}
	if logger == nil {
		return nil, domain.ErrInvalidLogger
	}
	return &CaptchaUC{cache: cache, logger: logger}, nil
}

// Issue создаёт новую капчу и сохраняет хэш ответа в Redis.
func (u *CaptchaUC) Issue(ctx context.Context) (domain.Captcha, error) {
	captcha, answerHash, err := domain.GenerateCaptcha()
	if err != nil {
		u.logger.Error("failed to generate captcha", "error", err)
		return domain.Captcha{}, fmt.Errorf("generate captcha: %w", err)
	}
	if err := u.cache.Set(ctx, domain.AuthCaptchaKey(captcha.ID), answerHash, domain.CaptchaTTL); err != nil {
		u.logger.Error("failed to store captcha", "error", err, "captcha_id", captcha.ID)
		return domain.Captcha{}, fmt.Errorf("store captcha: %w", err)
	}
	u.logger.Info("captcha issued", "captcha_id", captcha.ID)
	return captcha, nil
}
