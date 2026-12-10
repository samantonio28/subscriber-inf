package service

// SMTPMailer — продакшн-реализация domain.Mailer (ЛР №5).
// Отправляет письмо через настоящий SMTP-сервер (net/smtp из stdlib).
//
// В тестовых стендах SMTP-сервер — Mailpit (docker): принимает письма на
// :1025, веб-интерфейс и HTTP API для чтения писем — на :8025. E2E/BDD-тесты
// забирают одноразовый код именно через Mailpit API — т.е. письмо реально
// проходит путь SMTP-отправки.
//
// Включается переменной окружения SMTP_HOST (host:port). Если SMTP_HOST не
// задан, delivery использует OutboxMailer (Redis-эмуляция почтового ящика).

import (
	"context"
	"fmt"
	"net/smtp"
	"os"
	"strings"

	"github.com/samantonio28/subscriber-inf/internal/domain"
)

type SMTPMailer struct {
	host string // host:port SMTP-сервера
	from string
}

var _ domain.Mailer = (*SMTPMailer)(nil)

func NewSMTPMailer(host, from string) (*SMTPMailer, error) {
	if host == "" {
		return nil, fmt.Errorf("smtp host is empty")
	}
	if from == "" {
		from = "noreply@subscriber-inf.local"
	}
	return &SMTPMailer{host: host, from: from}, nil
}

// SMTPHost читает адрес SMTP-сервера из окружения (пусто = SMTP не используется).
func SMTPHost() string {
	return strings.TrimSpace(os.Getenv("SMTP_HOST"))
}

// Send отправляет письмо по SMTP (RFC 5321). Аутентификация не используется:
// тестовый SMTP (Mailpit) принимает письма без auth, в проде здесь
// добавляется smtp.PlainAuth.
func (m *SMTPMailer) Send(_ context.Context, to, subject, body string) error {
	if to == "" {
		return fmt.Errorf("mailer: recipient is empty")
	}
	msg := strings.Join([]string{
		"From: " + m.from,
		"To: " + to,
		"Subject: " + subject,
		"MIME-Version: 1.0",
		"Content-Type: text/plain; charset=UTF-8",
		"",
		body,
	}, "\r\n")
	if err := smtp.SendMail(m.host, nil, m.from, []string{to}, []byte(msg)); err != nil {
		return fmt.Errorf("smtp send to %s via %s: %w", to, m.host, err)
	}
	return nil
}
