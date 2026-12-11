# Standalone NAS SSH Console: serves the UI and connects to a NAS over SSH/SFTP.
FROM node:22-alpine AS ui
WORKDIR /ui
COPY frontend/package*.json ./
RUN npm ci --no-audit --no-fund
COPY frontend/ ./
RUN npm run build

FROM golang:1.26-alpine AS be
WORKDIR /src
COPY backend/ ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /nas_ssh_console .

FROM alpine:3.20
RUN adduser -D -u 10001 app && mkdir /data && chown app /data
COPY --from=be /nas_ssh_console /usr/local/bin/nas_ssh_console
COPY --from=ui /ui/dist /www
USER app
ENV NASSSH_STANDALONE=1 NASSSH_WWW=/www NASSSH_LISTEN_HOST=0.0.0.0 UGAPP_DATA_DIR=/data APP_HTTP_PORT=8022
# NASSSH_TARGET = the NAS address (default 127.0.0.1, only right with --network host on the NAS itself)
VOLUME /data
EXPOSE 8022
ENTRYPOINT ["nas_ssh_console"]
