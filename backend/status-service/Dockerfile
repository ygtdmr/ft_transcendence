# Build with the backend directory as context so the shared module is available:
#   docker build -f status-service/Dockerfile .   (run from backend/)
FROM golang:1.27.5 AS build

WORKDIR /src
COPY shared ./shared
COPY status-service ./status-service

WORKDIR /src/status-service
RUN CGO_ENABLED=0 GOWORK=off go build -trimpath -o /out/status-service ./cmd/server

FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=build /out/status-service /status-service

# 8080: the status page, its JSON and the service's own health.
EXPOSE 8080
ENTRYPOINT ["/status-service"]
