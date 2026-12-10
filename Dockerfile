# WebLab #6 — сборка всех бинарей SOA: gateway, usersvc, catalogsvc, subsvc, statssvc.
FROM golang:1.26-alpine
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download

RUN mkdir -p /logs /app/bin
COPY . .

# Generate OpenAPI server/types/client from doc.yaml + openapi.yaml (output is gitignored)
RUN go generate

# Собираем все сервисы (а не `go run`) — быстрее старт и устойчивость под нагрузкой.
RUN go build -ldflags "-s -w" -o /app/bin/gateway ./cmd/gateway \
 && go build -ldflags "-s -w" -o /app/bin/usersvc ./cmd/usersvc \
 && go build -ldflags "-s -w" -o /app/bin/catalogsvc ./cmd/catalogsvc \
 && go build -ldflags "-s -w" -o /app/bin/subsvc ./cmd/subsvc \
 && go build -ldflags "-s -w" -o /app/bin/statssvc ./cmd/statssvc \
 && go build -ldflags "-s -w" -o /app/bin/seed ./scripts/seed \
 && go build -ldflags "-s -w" -o /app/bin/cli ./cmd/cli

CMD ["/app/bin/gateway"]
