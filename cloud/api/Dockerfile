# syntax=docker/dockerfile:1
# Go-API van het slingbag-platform. Bouwen vanuit cloud/api:
#   docker build -t slingbag-api:0.1.0 --build-arg VERSION=0.1.0 .
# De migraties zitten ingebed in de binary; de container heeft geen shell en draait niet als root.

FROM golang:1.26-bookworm AS build
WORKDIR /src
ENV CGO_ENABLED=0 GOOS=linux GOFLAGS=-trimpath
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
ARG VERSION=dev
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    go build -tags timetzdata -ldflags "-s -w -X main.Version=${VERSION}" -o /out/api ./cmd/api

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/api /api
USER nonroot:nonroot
EXPOSE 8080
ENV HTTP_ADDR=:8080 LOG_FORMAT=json API_ENV=prod
# Container Apps controleert /healthz (liveness) en /readyz (readiness); zie infra/main.bicep.
ENTRYPOINT ["/api"]
