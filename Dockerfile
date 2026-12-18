# syntax=docker/dockerfile:1

FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# The SQLite driver is pure Go, so the binary is fully static.
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/arbitrage ./cmd/arbitrage

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/arbitrage /usr/local/bin/arbitrage
# The database and an optional config.yaml live in /data, which is the
# working directory, so the default relative paths point there.
WORKDIR /data
VOLUME /data
ENTRYPOINT ["arbitrage"]
# Start idle: no request is sent until a collection is started explicitly,
# e.g. `docker exec -d arbitrage arbitrage collect -watch`.
CMD ["idle"]
