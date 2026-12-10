package tracing

import (
	"os"

	"go.opentelemetry.io/otel/sdk/resource"
	"go.opentelemetry.io/otel/semconv/v1.26.0"
)

// newResource описывает источник трейсов: имя сервиса + экземпляр.
func newResource(serviceName string) *resource.Resource {
	instance := os.Getenv("INSTANCE")
	if instance == "" {
		instance = serviceName
	}
	return resource.NewWithAttributes(
		semconv.SchemaURL,
		semconv.ServiceName(serviceName),
		semconv.ServiceInstanceID(instance),
	)
}
