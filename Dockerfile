# Everything is built on the build machine's platform, so no emulation is needed.
FROM --platform=$BUILDPLATFORM ghcr.io/pnpm/pnpm:12.29.0@sha256:c1e1c5314d3d41c540c138073b33094f482ebbff3e8b6f80e3ad62157664377c AS pnpm

FROM --platform=$BUILDPLATFORM node:24.24.0-trixie-slim@sha256:fc3d17e5f2086c620cceb5410af6a7b1e44e6e3079865fbd991101784c896fe6 AS ui
WORKDIR /src/ui
COPY --from=pnpm /opt/pnpm /opt/pnpm
ENV PATH="/opt/pnpm:$PATH"
COPY ui/package.json ui/pnpm-lock.yaml ui/pnpm-workspace.yaml ./
RUN pnpm install --frozen-lockfile
COPY docs/design/tokens.css ../docs/design/
COPY ui/ ./
RUN pnpm run build
COPY scripts/licenses.sh ../scripts/
RUN ../scripts/licenses.sh ui /out/licenses/ui

FROM --platform=$BUILDPLATFORM golang:1.27.4@sha256:6c84d962396dfb090cedb41e7ec9e9f979888641bb159a317a2bcb11c4f99bd5 AS build
ARG TARGETARCH
WORKDIR /src
COPY scripts/fetch-rustic.sh scripts/licenses.sh scripts/
RUN scripts/fetch-rustic.sh "linux-$TARGETARCH" /out/rustic
RUN scripts/licenses.sh rustic /out/rustic /out/licenses/rustic
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=ui /src/internal/service/web/dist internal/service/web/dist
RUN CGO_ENABLED=0 GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /out/rusticle .
RUN scripts/licenses.sh go /out/rusticle /out/licenses/go && cp LICENSE /out/licenses/

# Has CA certificates and time zones, but no shell. Runs as root.
FROM gcr.io/distroless/static-debian13@sha256:4c2cd1dee442c9a99924a378c7c126fac8fef14771579ef567c3f2bdd7a5122a
COPY --from=build /out/rusticle /out/rustic /usr/local/bin/
COPY --from=build /out/licenses /licenses
COPY --from=ui /out/licenses /licenses
LABEL org.opencontainers.image.title="Rusticle" \
	org.opencontainers.image.description="Backs up a NAS to AWS Glacier storage classes with rustic. Beta: keep another copy of your data." \
	org.opencontainers.image.source="https://github.com/rioam2/rusticle-s3-glacier-backup"
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=10s --start-period=30s --start-interval=1s CMD ["rusticle", "healthcheck"]
ENTRYPOINT ["rusticle"]
