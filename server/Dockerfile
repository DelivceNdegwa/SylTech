# syntax=docker/dockerfile:1.7
# syld: Syltech's server, with the dashboard built into it. Built with the frontend as a second context:
#   docker buildx build --build-context frontend=../frontend --target gateway server

# The dashboard: Next.js static export (only the files the build needs are copied, never node_modules).
FROM node:20-alpine AS web
WORKDIR /app
COPY --from=frontend package.json package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci --no-audit --no-fund
COPY --from=frontend next.config.ts tsconfig.json postcss.config.mjs ./
COPY --from=frontend scripts ./scripts
COPY --from=frontend public ./public
COPY --from=frontend src ./src
ENV NEXT_TELEMETRY_DISABLED=1
RUN npm run build \
 # text files gzipped once here, so neither syld nor Caddy compresses them per request
 && find out -type f \( -name '*.html' -o -name '*.js' -o -name '*.css' -o -name '*.txt' -o -name '*.json' -o -name '*.svg' \) \
      -size +1k -exec gzip -9 -k -n {} +

FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
COPY --from=web /app/out ./internal/web/dist
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /syld ./cmd/syld

# syld plus the OpenVPN binary (RouterOS 6 routers), iproute2 to create wg0 and openssl for the hub's certificate.
# No Python, no Node.
FROM alpine:3.22 AS gateway
RUN apk add --no-cache openvpn iproute2 openssl ca-certificates
COPY --from=build /syld /usr/local/bin/syld
ENTRYPOINT ["/usr/local/bin/syld"]
CMD ["gateway"]

# Local development (docker-compose.yml): the same server without the dashboard, which `next dev` serves with hot
# reload instead. Skips the Node build, so a rebuild after a Go change takes seconds.
FROM golang:1.27-alpine AS build-dev
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -o /syld ./cmd/syld

FROM alpine:3.22 AS dev
RUN apk add --no-cache openvpn iproute2 openssl ca-certificates
COPY --from=build-dev /syld /usr/local/bin/syld
ENTRYPOINT ["/usr/local/bin/syld"]
CMD ["gateway"]
