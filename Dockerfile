FROM --platform=$BUILDPLATFORM golang:1.26.11-alpine@sha256:ecb67f987aa1a57794c91d19ade7ae0209f2f0f5496aaef9e6ae85ddf92d02ab AS build
WORKDIR /src
# Checkout tests may stage an unreleased Direct module. Publication passes
# GOWORK=off and builds only against the exact versions in server/go.mod.
ARG GOWORK=/src/go.work
ENV GOTOOLCHAIN=local GOWORK=$GOWORK CGO_ENABLED=0
COPY go.work ./
COPY server/ ./server/
COPY sdks/go/ ./sdks/go/
COPY pb/ ./pb/

ARG TARGETOS
ARG TARGETARCH
ENV GOOS=$TARGETOS GOARCH=$TARGETARCH
RUN mkdir -p /rootfs/usr/local/bin && \
    go -C server build -mod=readonly -trimpath -buildvcs=false -o /rootfs/usr/local/bin/ ./cmd/...

# Include the notices for linked dependencies and the pinned analysis tables.
RUN set -eu; \
    licenses=/rootfs/usr/share/licenses; \
    mkdir -p "$licenses/go"; \
    cp sdks/go/direct/internal/index/UNICODE-LICENSE.txt "$licenses/"; \
    cp "$(go env GOROOT)"/LICENSE "$(go env GOROOT)"/PATENTS "$licenses/go/"; \
    go -C server list -mod=readonly -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Dir}}{{end}}{{end}}' \
        ./cmd/... > /tmp/modules; \
    sort -u /tmp/modules | while read -r module directory; do \
        [ -n "$module" ] || continue; \
        mkdir -p "$licenses/$module"; \
        for notice in "$directory"/LICENSE* "$directory"/NOTICE* "$directory"/PATENTS*; do \
            if [ -f "$notice" ]; then cp "$notice" "$licenses/$module/"; fi; \
        done; \
    done

FROM scratch
COPY --from=build /rootfs/ /
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/searchlight"]
