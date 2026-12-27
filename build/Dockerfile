FROM --platform=$BUILDPLATFORM golang:1.27.5-trixie AS builder

ENV GO111MODULE=on CGO_ENABLED=0
WORKDIR /work
ARG TARGETOS TARGETARCH
# The regolibrary release whose frameworks the hub bundles: latest, or a tag such as v2.0.39.
ARG regolibrary_version=latest

# The overlay replaces the committed catalogue in this build only.
RUN --mount=target=. \
    --mount=type=cache,target=/root/.cache/go-build \
    --mount=type=cache,target=/go/pkg \
    go run ./hack/compliance-map -version "$regolibrary_version" -out /tmp/regolibrary.json && \
    echo '{"Replace":{"/work/internal/frameworks/regolibrary.json":"/tmp/regolibrary.json"}}' > /tmp/overlay.json && \
    GOOS=$TARGETOS GOARCH=$TARGETARCH go build -overlay /tmp/overlay.json -o /out/multi-cluster-hub ./cmd/multi-cluster-hub

FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5

COPY --from=builder /out/multi-cluster-hub /usr/bin/multi-cluster-hub

ARG image_version
ENV RELEASE=$image_version

ENTRYPOINT ["multi-cluster-hub"]
