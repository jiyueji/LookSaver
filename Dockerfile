# syntax=docker/dockerfile:1

# ---------- 1. 前端构建 ----------
FROM node:22-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json* ./
RUN npm ci --registry=https://registry.npmmirror.com || npm install --registry=https://registry.npmmirror.com
COPY web/ ./
# vite outDir 为 ../internal/web/dist
RUN npm run build

# ---------- 2. 后端构建 ----------
FROM golang:1.26-alpine AS api
WORKDIR /src
ENV CGO_ENABLED=0 GOOS=linux
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
COPY --from=web /src/internal/web/dist ./internal/web/dist
ARG VERSION=dev
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/looksaver ./cmd/looksaver
# 运行层是非 root（uid/gid 65532），镜像里必须有一个属于它的 /data。
# 否则 VOLUME 声明出来的匿名卷归 root 所有，首次启动就写不进数据库（unable to open database file）。
RUN mkdir -p /out/data && chown -R 65532:65532 /out/data

# ---------- 3. 运行镜像 ----------
FROM gcr.io/distroless/static-debian12:nonroot
WORKDIR /
COPY --from=api /out/looksaver /looksaver
COPY --from=api --chown=65532:65532 /out/data /data
ENV LOOKSAVER_ADDR=:8080 \
    LOOKSAVER_DB=/data/looksaver.db \
    LOOKSAVER_WEB_DIR=
EXPOSE 8080
VOLUME ["/data"]
HEALTHCHECK --interval=30s --timeout=3s --start-period=10s --retries=3 \
  CMD ["/looksaver", "healthcheck"]
ENTRYPOINT ["/looksaver"]
CMD ["serve"]
