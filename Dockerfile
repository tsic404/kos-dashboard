# The desktop front's image. The published tag is the one deploy/kos-dashboard.yaml
# names, so what a deployment runs is exactly what this file builds.
FROM golang:1.27-alpine AS build

WORKDIR /src
ENV CGO_ENABLED=0
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN go build -trimpath -ldflags="-s -w" -o /out/kos-dashboard ./cmd/kos-dashboard
RUN go build -trimpath -ldflags="-s -w" -o /out/kos-dashboard-assets-readback ./cmd/kos-dashboard-assets-readback

FROM alpine:3.22

# The process serves application assets from a directory the deployment mounts
# over this one (KOSD-C-73); the path exists so a deployment may run without it.
RUN adduser -D -u 65532 -h /var/lib/kosd kos \
    && mkdir -p /var/lib/kosd/app-assets \
    && chown -R 65532:65532 /var/lib/kosd
COPY --from=build /out/kos-dashboard /usr/local/bin/kos-dashboard
COPY --from=build /out/kos-dashboard-assets-readback /usr/local/bin/kos-dashboard-assets-readback

USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/kos-dashboard"]
