// Package events — асинхронное взаимодействие сервисов через RabbitMQ.
// Топик-обменник subscriber.events; события JSON с event_id (UUID).
// Публикация after-commit (at-least-once), потребитель идемпотентен
// (дедупликация по event_id через Redis SETNX) и переносит traceparent.
package events

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/rabbitmq/amqp091-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"
)

const (
	// Exchange — топик-обменник событий домена.
	Exchange = "subscriber.events"

	// Типы событий.
	SubscriptionCreated = "subscription.created"
	SubscriptionUpdated = "subscription.updated"
	SubscriptionDeleted = "subscription.deleted"
	UserReferred        = "user.referred"
)

// Event — конверт события между сервисами.
type Event struct {
	ID         string          `json:"event_id"`     // UUID для дедупликации
	Type       string          `json:"type"`         // subscription.created и т.п.
	OccurredAt time.Time       `json:"occurred_at"`  // момент публикации
	TraceID    string          `json:"trace_id"`     // trace_id породившей операции
	Payload    json.RawMessage `json:"payload"`      // схема зависит от типа
}

// SubscriptionPayload — полезная нагрузка подписочных событий.
type SubscriptionPayload struct {
	SubID       int    `json:"sub_id"`
	UserID      string `json:"user_id"`
	ServiceName string `json:"service_name"`
	Price       int    `json:"price"`
	SubType     string `json:"sub_type"`
}

// ReferredPayload — полезная нагрузка user.referred (замена DB-триггера 009).
type ReferredPayload struct {
	ReferrerID string `json:"referrer_id"`
	ReferredID string `json:"referred_id"`
}

// Publisher публикует события в exchange.
type Publisher struct {
	ch *amqp091.Channel
}

// NewPublisher подключается к RabbitMQ и объявляет обменник.
// Соединение переподключается лениво: publish при недоступном брокере вернёт ошибку.
func NewPublisher(url string) (*Publisher, error) {
	conn, err := amqp091.Dial(url)
	if err != nil {
		return nil, fmt.Errorf("rabbitmq dial: %w", err)
	}
	ch, err := conn.Channel()
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("rabbitmq channel: %w", err)
	}
	if err := ch.ExchangeDeclare(Exchange, "topic", true, false, false, false, nil); err != nil {
		conn.Close()
		return nil, fmt.Errorf("declare exchange: %w", err)
	}
	return &Publisher{ch: ch}, nil
}

// Publish сериализует payload и публикует событие.
// Контекст трейсинга кладётся в заголовок traceparent — консюмер продолжает трейс.
func (p *Publisher) Publish(ctx context.Context, eventType string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal payload: %w", err)
	}

	ev := Event{
		ID:         uuid.NewString(),
		Type:       eventType,
		OccurredAt: time.Now().UTC(),
		Payload:    raw,
	}
	if sc := trace.SpanContextFromContext(ctx); sc.HasTraceID() {
		ev.TraceID = sc.TraceID().String()
	}
	body, err := json.Marshal(ev)
	if err != nil {
		return fmt.Errorf("marshal event: %w", err)
	}

	headers := amqp091.Table{}
	otel.GetTextMapPropagator().Inject(ctx, amqpHeaderCarrier(headers))

	return p.ch.PublishWithContext(ctx,
		Exchange, eventType, // routing key = тип события
		false, false,
		amqp091.Publishing{
			ContentType:  "application/json",
			Headers:      headers,
			Body:         body,
			DeliveryMode: amqp091.Persistent,
		})
}

func (p *Publisher) Close() error {
	return p.ch.Close()
}

// amqpHeaderCarrier адаптирует amqp091.Table под интерфейс propagation.TextMapCarrier.
type amqpHeaderCarrier amqp091.Table

func (c amqpHeaderCarrier) Get(key string) string {
	if v, ok := c[key]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

func (c amqpHeaderCarrier) Set(key, value string) { c[key] = value }

func (c amqpHeaderCarrier) Keys() []string {
	keys := make([]string, 0, len(c))
	for k := range c {
		keys = append(keys, k)
	}
	return keys
}
