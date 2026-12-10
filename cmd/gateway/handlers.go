package main

import (
	"net/http"

	"github.com/samantonio28/subscriber-inf/internal/api"
	apiv2 "github.com/samantonio28/subscriber-inf/internal/api/v2"
	"github.com/samantonio28/subscriber-inf/internal/gateway"
)

// apiv2Handler — сгенерированный маршрутизатор v2 (openapi.yaml).
func apiv2Handler(gw *gateway.Gateway) http.Handler {
	return apiv2.Handler(gw)
}

// apiv1Handler — сгенерированный маршрутизатор v1 (doc.yaml).
func apiv1Handler(gw *gateway.Gateway) http.Handler {
	return api.Handler(gateway.NewV1(gw))
}
