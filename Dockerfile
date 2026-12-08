# syntax=docker/dockerfile:1
# 从源码构建前端和 Go 程序，无需预先准备 dist/<架构>/artex。
# 默认内置 PostgreSQL：docker build -t artex:bundled .
# 原有外部数据库 Compose：docker build --target external -t artex:local .
FROM node:22-bookworm-slim AS frontend
WORKDIR /src/web
ENV NEXT_TELEMETRY_DISABLED=1
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build:static

FROM golang:1.26.3-bookworm AS builder
WORKDIR /src
# 支持通过构建参数覆盖代理；使用 | 让网络超时也能回退到下一来源。
ARG GOPROXY="https://goproxy.cn|https://proxy.golang.org|direct"
ENV GOPROXY=${GOPROXY}
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=frontend /src/web/out/ ./server/webui/dist/
# BuildKit 自动提供 TARGETARCH；经典 Docker builder 使用构建环境的架构。
ARG TARGETARCH
ARG ARTEX_BUILD_VERSION=dev
RUN CGO_ENABLED=0 GOOS=linux GOARCH="${TARGETARCH:-$(go env GOARCH)}" \
    go build -tags embedui -trimpath \
      -ldflags "-s -w -buildid= -X main.version=${ARTEX_BUILD_VERSION#v}" \
      -o /out/artex ./cmd/artex

FROM python:3.12-slim-bookworm AS external
# 常用工具：ripgrep / curl / vim，加一批 recon 常备件（按需增删）。
# Node 从 NodeSource 装 20.x：bookworm 自带的 apt nodejs 是 18，Playwright 要求 >=20。
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates ripgrep curl wget vim git jq unzip \
      dnsutils iputils-ping netcat-openbsd inetutils-telnet whois nmap \
    && curl -fsSL https://deb.nodesource.com/setup_20.x | bash - \
    && apt-get install -y --no-install-recommends nodejs \
    && rm -rf /var/lib/apt/lists/*
# 预装 Playwright MCP 与 CLI（全局），运行时不再 npx 联网下载。
# @playwright/mcp：browser MCP 直接 `npx @playwright/mcp`（已全局装好，无需 -y/@latest）。
# @playwright/cli：提供 playwright-cli，装完顺带 --help 验证可执行。
# 再装 playwright（提供浏览器管理），装完用 --with-deps 预置 chromium 及其系统依赖，
# 这样容器内 MCP/CLI 首次启动即可用，不再联网下载浏览器。
RUN npm install -g @playwright/mcp@latest @playwright/cli@latest playwright@latest \
    && playwright-cli --help \
    && playwright install --with-deps chromium \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /app
COPY --from=builder /out/artex /app/artex
# 守护启动脚本：进程退出后按退出码决定是否重新拉起，页面一键更新靠它完成换装。
# 它同时负责把 SIGTERM 转发给 artex —— docker stop 只把信号发给 PID 1，
# 不转发的话 artex 收不到、做不了优雅关闭，10 秒后被 SIGKILL 硬杀。
COPY start.sh /app/start.sh
RUN chmod +x /app/artex /app/start.sh
COPY skills/ /app/skills/
# 持久化由部署时显式挂载，避免 /app/data 匿名卷遮住迁移卷中的数据。
EXPOSE 8787 8788
# 认证状态接口读取 PostgreSQL；尚未初始化密码也返回成功。
HEALTHCHECK --interval=5s --timeout=3s --start-period=10s --retries=3 \
  CMD curl --noproxy '*' --fail --silent --show-error --max-time 2 \
      http://127.0.0.1:8787/api/auth/status || exit 1
ENTRYPOINT ["/app/start.sh"]
CMD ["-addr", ":8787", "-proxy", ":8788"]

# 默认镜像自带 PostgreSQL；原来的外部数据库部署可用 --target external 构建。
FROM external AS bundled
RUN install -d /usr/share/postgresql-common/pgdg /etc/postgresql-common \
    && curl -fsSL https://www.postgresql.org/media/keys/ACCC4CF8.asc \
         -o /usr/share/postgresql-common/pgdg/apt.postgresql.org.asc \
    && echo 'deb [signed-by=/usr/share/postgresql-common/pgdg/apt.postgresql.org.asc] https://apt.postgresql.org/pub/repos/apt bookworm-pgdg main' > /etc/apt/sources.list.d/pgdg.list \
    && echo 'create_main_cluster = false' > /etc/postgresql-common/createcluster.conf \
    && apt-get update \
    && apt-get install -y --no-install-recommends postgresql-16 tini \
    && rm -rf /var/lib/apt/lists/*
# 固定 UID/GID，复制数据卷后仍可直接读写；不依赖 SETUID/CHOWN 等运行时 capability。
RUN groupadd --gid 10001 artex \
    && useradd --uid 10001 --gid 10001 --create-home --shell /bin/sh artex \
    && install -d /opt/artex/runtime \
    && mv /app/artex /app/start.sh /opt/artex/runtime/ \
    && mv /app/skills /opt/artex/builtin-skills \
    && mv /root/.cache/ms-playwright /opt/playwright \
    && ln -s /app/jwt.key /opt/artex/runtime/jwt.key \
    && chown -R artex:artex /app /opt/artex/runtime
COPY docker/entrypoint.py /opt/artex/entrypoint.py
ENV PLAYWRIGHT_BROWSERS_PATH=/opt/playwright
WORKDIR /opt/artex/runtime
USER 10001:10001
# 不声明 VOLUME，避免匿名卷覆盖平台选中的命名卷。部署时挂载到 /app。
HEALTHCHECK --interval=5s --timeout=3s --start-period=30s --retries=6 \
  CMD curl --noproxy '*' --fail --silent --show-error --max-time 2 \
      http://127.0.0.1:8787/api/auth/status || exit 1
ENTRYPOINT ["/usr/bin/tini", "--", "python3", "/opt/artex/entrypoint.py"]
CMD ["-addr", ":8787", "-proxy", ":8788"]
