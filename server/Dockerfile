# syntax=docker/dockerfile:1.7
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /syld ./cmd/syld

# The gateway: syld plus the OpenVPN binary (RouterOS 6 routers), iproute2 to create wg0 and openssl for the
# hub's certificate. No Python.
FROM alpine:3.22 AS gateway
RUN apk add --no-cache openvpn iproute2 openssl ca-certificates
COPY --from=build /syld /usr/local/bin/syld
ENTRYPOINT ["/usr/local/bin/syld"]
CMD ["gateway"]
