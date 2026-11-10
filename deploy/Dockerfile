# Build from the repository root:
#   docker buildx build --platform linux/amd64 -f deploy/Dockerfile -t harbor-server .
FROM node:22-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json* ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/web/dist ./web/dist
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/harbor-server ./cmd/server

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata && adduser -D -u 10001 harbor && mkdir -p /data /downloads && chown harbor /data /downloads
USER harbor
WORKDIR /data
ENV HARBOR_ADDR=:8080 HARBOR_DB=/data/harbor.db HARBOR_DOWNLOADS=/downloads
COPY --from=build /out/harbor-server /usr/local/bin/harbor-server
EXPOSE 8080
VOLUME ["/data"]
# /api/session answers 200 whether or not anyone is signed in, and it reads the database.
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s --retries=3 \
  CMD wget -q -O /dev/null http://127.0.0.1:8080/api/session || exit 1
ENTRYPOINT ["harbor-server"]
