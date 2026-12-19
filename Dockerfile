# Everything is built on the build machine's platform, so no emulation is needed.
FROM --platform=$BUILDPLATFORM golang:1.27.4@sha256:6c84d962396dfb090cedb41e7ec9e9f979888641bb159a317a2bcb11c4f99bd5 AS build
ARG TARGETARCH
WORKDIR /src
COPY scripts/fetch-rustic.sh scripts/
RUN scripts/fetch-rustic.sh "linux-$TARGETARCH" /out/rustic
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /out/rusticle .

# Has CA certificates and time zones, but no shell. Runs as root.
FROM gcr.io/distroless/static-debian13@sha256:4c2cd1dee442c9a99924a378c7c126fac8fef14771579ef567c3f2bdd7a5122a
COPY --from=build /out/rusticle /out/rustic /usr/local/bin/
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=10s --start-period=30s --start-interval=1s CMD ["rusticle", "healthcheck"]
ENTRYPOINT ["rusticle"]
