FROM node:22-bookworm-slim AS frontend
WORKDIR /src
COPY package.json package-lock.json tsconfig.json ./
COPY apps/server-web/package.json apps/server-web/package.json
COPY apps/desktop/package.json apps/desktop/package.json
COPY packages/ui/package.json packages/ui/package.json
RUN npm ci
COPY apps/server-web apps/server-web
COPY packages/ui packages/ui
RUN npm run build:web

FROM golang:1.25-bookworm AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY server server
COPY contracts contracts
COPY apps/server-web/assets*.go apps/server-web/
COPY --from=frontend /src/apps/server-web/dist apps/server-web/dist
RUN CGO_ENABLED=0 go build -trimpath -tags webui -ldflags="-s -w" -o /out/tokenplangate ./server/cmd/tokenplangate

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl tzdata \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd -g 10001 tokenplangate && useradd -u 10001 -g 10001 -M tokenplangate \
    && install -d -m 0700 -o tokenplangate -g tokenplangate /data
COPY --from=builder /out/tokenplangate /usr/local/bin/tokenplangate
USER 10001:10001
VOLUME ["/data"]
EXPOSE 8300
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s CMD ["curl", "-fsS", "http://127.0.0.1:8300/healthz"]
ENTRYPOINT ["/usr/local/bin/tokenplangate"]
CMD ["serve", "--data", "/data", "--host", "0.0.0.0"]
