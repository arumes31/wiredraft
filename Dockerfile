FROM --platform=$BUILDPLATFORM node:24.24.0-alpine3.25@sha256:deb5d6677935319519001805859a80efb24b45a7e9e291f574809f3b938eba6f AS frontend
WORKDIR /app
COPY package.json package-lock.json ./
RUN npm ci --ignore-scripts
COPY scripts/minify-js.mjs scripts/minify-js.mjs
COPY web/static/js web/static/js
RUN npm run minify:js

# CI overrides this stage with its prepared minified-js build context.
FROM scratch AS minified-js
COPY --from=frontend /app/.quality-data/minified-js/ /

FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS builder
WORKDIR /app
COPY . .
COPY --from=minified-js / /app/web/static/js/
ARG TARGETOS
ARG TARGETARCH
ARG WIREDRAFT_BUILD_REVISION=development
RUN rm -f web/static/js/manifest.json && \
    CGO_ENABLED=0 GOOS="$TARGETOS" GOARCH="$TARGETARCH" go build \
      -trimpath -ldflags="-s -w -buildid= -X wiredraft/internal/handler.BuildRevision=${WIREDRAFT_BUILD_REVISION}" -o /wiredraft ./cmd/server
RUN mkdir -p /media

FROM scratch
LABEL org.opencontainers.image.source="https://github.com/arumes31/wiredraft"
COPY --from=builder --chown=10001:10001 /wiredraft /wiredraft
COPY --from=builder --chown=10001:10001 /media /media
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
USER 10001:10001
EXPOSE 8080
HEALTHCHECK --interval=15s --timeout=4s --start-period=5s --retries=3 CMD ["/wiredraft", "-healthcheck"]
ENTRYPOINT ["/wiredraft"]
