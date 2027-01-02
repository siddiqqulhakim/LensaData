# syntax=docker/dockerfile:1

FROM node:24-alpine AS builder
WORKDIR /web

COPY package.json package-lock.json ./
RUN npm ci

COPY . .
RUN npm run build

# --- runtime: Unprivileged Nginx static + reverse proxy ---
FROM nginxinc/nginx-unprivileged:alpine AS runtime
USER root
RUN apk upgrade --no-cache
USER 101
ENV NGINX_RESOLVER=127.0.0.11 \
    API_UPSTREAM=http://api:8080 \
    NGINX_ENVSUBST_FILTER="^(NGINX_RESOLVER|API_UPSTREAM)$"
COPY nginx.conf /etc/nginx/templates/default.conf.template
COPY --from=builder /web/dist /usr/share/nginx/html
EXPOSE 8080
HEALTHCHECK --interval=10s --timeout=3s --retries=5 \
  CMD wget -q -O /dev/null http://127.0.0.1:8080/ || exit 1
