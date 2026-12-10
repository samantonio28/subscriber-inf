package events

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"time"

	"github.com/rabbitmq/amqp091-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
)

// Handler обрабатывает одно событие. Возврат ошибки = NACK + requeue.
type Handler func(ctx context.Context, ev Event) error

// Deduplicator проверяет, обрабатывалось ли событие (идемпотентность консюмера).
// Реализация на Redis SETNX: первый обработчик "бронирует" event_id.
type Deduplicator interface {
	// Claim возвращает true, если событие увидено впервые (и резервирует его).
	Claim(ctx context.Context, eventID string) (bool, error)
}

// ConsumerOptions — параметры консюмера.
type ConsumerOptions struct {
	URL         string        // amqp://...
	Queue       string        // имя очереди (durable)
	RoutingKeys []string      // подписки на типы событий
	Service     string        // имя сервиса (для спанов)
	Dedup       Deduplicator  // опционально: дедупликация по event_id
	OnDedupSkip func(ev Event) // опционально: лог при пропуске дубля
}

// Consumer — конкурентный потребитель (несколько экземпляров сервиса
// делят одну очередь: RabbitMQ сам балансирует доставки).
type Consumer struct {
	conn   *amqp091.Connection
	opts   ConsumerOptions
	closed chan struct{}
}

// NewConsumer подключается, объявляет очередь и привязки.
func NewConsumer(opts ConsumerOptions) (*Consumer, error) {
	conn, err := amqp091.Dial(opts.URL)
	if err != nil {
		return nil, fmt.Errorf("rabbitmq dial: %w", err)
	}
	ch, err := conn.Channel()
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("rabbitmq channel: %w", err)
	}
	defer ch.Close()

	if _, err := ch.QueueDeclare(opts.Queue, true, false, false, false, nil); err != nil {
		conn.Close()
		return nil, fmt.Errorf("declare queue: %w", err)
	}
	for _, key := range opts.RoutingKeys {
		if err := ch.QueueBind(opts.Queue, key, Exchange, false, nil); err != nil {
			conn.Close()
			return nil, fmt.Errorf("bind %s: %w", key, err)
		}
	}
	return &Consumer{conn: conn, opts: opts, closed: make(chan struct{})}, nil
}

// Run блокирующий цикл потребления. Вызывается в отдельной горутине.
func (c *Consumer) Run(ctx context.Context, h Handler) error {
	ch, err := c.conn.Channel()
	if err != nil {
		return fmt.Errorf("rabbitmq channel: %w", err)
	}
	defer ch.Close()

	// Fair dispatch: не больше одной неактованной доставки на консюмера.
	if err := ch.Qos(1, 0, false); err != nil {
		return fmt.Errorf("qos: %w", err)
	}

	deliveries, err := ch.Consume(c.opts.Queue, "", false, false, false, false, nil)
	if err != nil {
		return fmt.Errorf("consume: %w", err)
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-c.closed:
			return nil
		case d, ok := <-deliveries:
			if !ok {
				return fmt.Errorf("delivery channel closed")
			}
			c.handleDelivery(ctx, d, h)
		}
	}
}

func (c *Consumer) handleDelivery(ctx context.Context, d amqp091.Delivery, h Handler) {
	// Продолжаем трейс породившей операции: traceparent из заголовков.
	carrier := propagation.MapCarrier{}
	for k, v := range d.Headers {
		if s, ok := v.(string); ok {
			carrier[k] = s
		}
	}
	trCtx := otel.GetTextMapPropagator().Extract(ctx, carrier)
	tracer := otel.GetTracerProvider().Tracer(c.opts.Service)
	trCtx, span := tracer.Start(trCtx, "consume "+d.RoutingKey)
	defer span.End()

	var ev Event
	if err := json.Unmarshal(d.Body, &ev); err != nil {
		log.Printf("[events] неподдерживаемое сообщение, отбрасываю: %v", err)
		_ = d.Nack(false, false) // отравленное сообщение — не реqueue
		return
	}

	// Идемпотентность: дубль по event_id подтверждаем без обработки.
	if c.opts.Dedup != nil {
		first, err := c.opts.Dedup.Claim(trCtx, ev.ID)
		if err != nil {
			span.RecordError(err)
			_ = d.Nack(false, true)
			return
		}
		if !first {
			if c.opts.OnDedupSkip != nil {
				c.opts.OnDedupSkip(ev)
			}
			_ = d.Ack(false)
			return
		}
	}

	if err := h(trCtx, ev); err != nil {
		span.RecordError(err)
		log.Printf("[events] ошибка обработки %s: %v (requeue)", ev.Type, err)
		_ = d.Nack(false, true)
		return
	}
	_ = d.Ack(false)
}

func (c *Consumer) Close() error {
	close(c.closed)
	return c.conn.Close()
}

// RedisDedup — Deduplicator на Redis (SETNX с TTL).
// redisClient — интерфейс, чтобы не тянуть зависимость от internal/redis.
type redisSetNXCli interface {
	SetNX(ctx context.Context, key string, value any, expiration time.Duration) (bool, error)
}

type RedisDedup struct{ cli redisSetNXCli }

func NewRedisDedup(cli redisSetNXCli) *RedisDedup { return &RedisDedup{cli: cli} }

func (d *RedisDedup) Claim(ctx context.Context, eventID string) (bool, error) {
	return d.cli.SetNX(ctx, "evt:"+eventID, "1", 24*time.Hour)
}
