package domain

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

//go:generate mockgen -destination=../mocks/auth_cache.go -package=mocks . AuthCache
//go:generate mockgen -destination=../mocks/mailer.go -package=mocks . Mailer

// Ошибки аутентификации. Каждая ошибка мапится на конкретный HTTP-статус в
// delivery: ErrInvalidCredentials → 401, ErrAccountLocked → 423, ErrInvalidCode → 401.
var (
	ErrInvalidCredentials = errors.New("invalid credentials")
	ErrAccountLocked      = errors.New("account locked: too many failed login attempts")
	ErrInvalidCode        = errors.New("invalid or expired confirmation code")
	ErrEmailTaken         = errors.New("email already registered")
	ErrWeakSecret         = errors.New("login secret is too short (minimum 6 characters)")
	ErrCaptchaRequired    = errors.New("captcha required: too many failed login attempts")
	ErrInvalidCaptcha     = errors.New("invalid or expired captcha")
)

// Политика аутентификации (ЛР №5).
//
// Эскалация защиты первого фактора: бан аккаунта — крайняя мера.
//   - 1..4 неверных пароля подряд → обычный 401;
//   - с 5-го неверного пароля каждая попытка входа требует капчу
//     (одноразовую: после каждой неверной попытки нужна новая);
//   - 20-й неверный пароль → бан аккаунта (BanDuration).
// Второй фактор: 3 неверных кода подтверждения → бан.
const (
	// CaptchaAfterFailures — с какого номера неверной попытки входа требуется капча.
	CaptchaAfterFailures = 5
	// BanAfterFailures — сколько неверных паролей подряд ведёт к бану аккаунта.
	BanAfterFailures = 20
	// VerifyBanAfterFailures — сколько неверных кодов 2FA подряд ведёт к бану.
	VerifyBanAfterFailures = 3
	// BanDuration — длительность бана аккаунта (снимается восстановлением доступа).
	BanDuration = 15 * time.Minute
	// AuthCodeTTL — срок жизни одноразового кода подтверждения (2FA) и кода восстановления.
	AuthCodeTTL = 5 * time.Minute
	// FailuresTTL — срок жизни счётчиков неудачных попыток (пароль/код).
	FailuresTTL = 15 * time.Minute
	// CaptchaTTL — срок жизни капчи (вопрос/ответ).
	CaptchaTTL = 3 * time.Minute
	// MailOutboxTTL — срок жизни «письма» в почтовом ящике (Redis outbox).
	MailOutboxTTL = 10 * time.Minute
	// AuthCodeDigits — длина одноразового кода.
	AuthCodeDigits = 6
	// MinSecretLen — минимальная длина пароля.
	MinSecretLen = 6
)

// AuthCache — ключ-значение хранилище состояния аутентификации (Redis):
// счётчик неудачных попыток, флаг блокировки, одноразовые коды.
// Интерфейс совпадает с методами internal/redis.Client, поэтому клиент Redis
// реализует его напрямую, а в unit-тестах используется мок.
type AuthCache interface {
	Get(ctx context.Context, key string) (string, error)
	Set(ctx context.Context, key string, value any, expiration time.Duration) error
	Delete(ctx context.Context, key string) error
	Exists(ctx context.Context, key string) (bool, error)
}

// Mailer — отправка писем (второй фактор — email). Продакшн-реализация — SMTP;
// тестовая/dev-реализация — outbox в Redis (service.OutboxMailer), который
// E2E-тесты читают как «почтовый ящик» пользователя.
type Mailer interface {
	Send(ctx context.Context, to, subject, body string) error
}

// Ключи состояния аутентификации в Redis.
const (
	authFailuresPrefix = "auth:failures:"
	authLockPrefix     = "auth:lock:"
	authCodePrefix     = "auth:code:"
	authRecoveryPrefix = "auth:recovery:"
	mailOutboxPrefix   = "mail:outbox:"
)

// AuthFailuresKey — счётчик подряд идущих неудачных попыток входа.
func AuthFailuresKey(userID uuid.UUID) string {
	return authFailuresPrefix + userID.String()
}

// AuthLockKey — признак блокировки аккаунта.
func AuthLockKey(userID uuid.UUID) string {
	return authLockPrefix + userID.String()
}

// AuthCodeKey — одноразовый код 2FA текущей сессии входа.
func AuthCodeKey(userID uuid.UUID) string {
	return authCodePrefix + userID.String()
}

// AuthRecoveryCodeKey — код восстановления (снимает блокировку).
func AuthRecoveryCodeKey(email string) string {
	return authRecoveryPrefix + email
}

// AuthVerifyFailuresKey — счётчик подряд идущих неверных кодов 2FA.
func AuthVerifyFailuresKey(userID uuid.UUID) string {
	return authFailuresPrefix + "verify:" + userID.String()
}

// AuthCaptchaKey — хэш ответа капчи (одноразовой).
func AuthCaptchaKey(captchaID string) string {
	return "auth:captcha:" + captchaID
}

// MailOutboxKey — «почтовый ящик»: последнее письмо, отправленное на email.
func MailOutboxKey(email string) string {
	return mailOutboxPrefix + email
}

// GenerateAuthCode генерирует одноразовый цифровой код (crypto/rand).
func GenerateAuthCode() (string, error) {
	const digits = "0123456789"
	buf := make([]byte, AuthCodeDigits)
	if err := fillRandom(buf); err != nil {
		return "", err
	}
	for i, b := range buf {
		buf[i] = digits[int(b)%len(digits)]
	}
	return string(buf), nil
}

// HashAuthCode — SHA-256 кода (hex). В Redis хранится ТОЛЬКО хэш кода,
// а не сам код: утёкший дамп Redis не раскрывает действующие коды.
// Для 6-значного кода с TTL и лимитом попыток SHA-256 достаточен;
// сравнение — через crypto/subtle (constant-time), без тайминг-атак.
func HashAuthCode(code string) string {
	sum := sha256.Sum256([]byte(code))
	return hex.EncodeToString(sum[:])
}

// CheckAuthCode — constant-time сравнение хэша введённого кода с сохранённым.
func CheckAuthCode(storedHash, code string) bool {
	return subtle.ConstantTimeCompare([]byte(storedHash), []byte(HashAuthCode(code))) == 1
}

// SendAuthCodeLetter формирует тело письма с одноразовым кодом.
func SendAuthCodeLetter(code string) string {
	return fmt.Sprintf("Ваш код подтверждения: %s. Код действует %d минут.", code, int(AuthCodeTTL.Minutes()))
}

// SendRecoveryCodeLetter формирует тело письма с кодом восстановления.
func SendRecoveryCodeLetter(code string) string {
	return fmt.Sprintf("Ваш код восстановления доступа: %s. Код действует %d минут.", code, int(AuthCodeTTL.Minutes()))
}

func fillRandom(buf []byte) error {
	_, err := rand.Read(buf)
	return err
}

// Captcha — математическая капча: вопрос показываете пользователю,
// ответ хранится в Redis только в виде хэша.
type Captcha struct {
	ID       string `json:"captcha_id"`
	Question string `json:"question"`
}

// GenerateCaptcha создаёт одноразовую капчу: простой арифметический вопрос.
// Возвращает капчу (id + вопрос) и хэш правильного ответа для хранения в Redis.
func GenerateCaptcha() (Captcha, string, error) {
	// id — из crypto/rand, вопрос — два числа из диапазона 10..99.
	idBytes := make([]byte, 8)
	if _, err := rand.Read(idBytes); err != nil {
		return Captcha{}, "", err
	}
	id := hex.EncodeToString(idBytes)

	n1 := 10 + int(idBytes[0])%90
	n2 := 10 + int(idBytes[1])%90
	question := fmt.Sprintf("Сколько будет %d + %d?", n1, n2)
	answer := fmt.Sprint(n1 + n2)
	return Captcha{ID: id, Question: question}, HashAuthCode(answer), nil
}
