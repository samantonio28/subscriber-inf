// Package tracing — инициализация OpenTelemetry: экспорт трейсов в Tempo
// по OTLP/HTTP и распространение контекста (W3C traceparent) между сервисами.
// Единый идентификатор корреляции запроса — trace_id, он же попадает в логи.
package tracing

import (
	"context"
	"fmt"
	"os"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// Init инициализирует глобальный TracerProvider и пропагаторы.
// TEMPO_URL берётся из окружения (например, "tempo:4318").
// Возвращает shutdown для корректного сброса буферов при остановке.
func Init(ctx context.Context, serviceName string) (trace.TracerProvider, func(context.Context) error, error) {
	endpoint := os.Getenv("TEMPO_URL")
	if endpoint == "" {
		endpoint = "tempo:4318"
	}

	exporter, err := otlptracehttp.New(ctx,
		otlptracehttp.WithEndpoint(endpoint),
		otlptracehttp.WithInsecure(), // локальный стенд без TLS
	)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to create OTLP exporter: %w", err)
	}

	tp := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exporter),
		sdktrace.WithResource(newResource(serviceName)),
	)
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))
	return tp, tp.Shutdown, nil
}
