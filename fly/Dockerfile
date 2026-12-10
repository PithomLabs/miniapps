# Dockerfile — Distance reference demo Machine (WP3).
#
# Builds the pinned Go toolchain binaries (serve, dbctl,
# notify-stub) and runs them behind entrypoint.sh. No secrets in
# the image (all arrive as Fly secrets at runtime). The agent
# binary is NOT shipped here — it runs on the Sprite.
ARG GO_VERSION=1.27.3

FROM golang:${GO_VERSION}-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o /out/serve ./distance/local/cmd/serve \
 && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o /out/dbctl ./distance/db/cmd/dbctl \
 && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o /out/notify-stub ./distance/local/cmd/notify-stub

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates \
 && rm -rf /var/lib/apt/lists/* \
 && useradd --create-home --shell /bin/sh app
COPY --from=build /out/serve /out/dbctl /out/notify-stub /usr/local/bin/
COPY fly/entrypoint.sh /usr/local/bin/entrypoint.sh
RUN chmod +x /usr/local/bin/entrypoint.sh \
 && chown -R app:app /usr/local/bin
USER app
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
