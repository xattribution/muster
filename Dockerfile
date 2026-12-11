# syntax=docker/dockerfile:1
# Cross-compiles on the build machine, so a multi-arch build runs only the final
# stage's mkdir under emulation.
FROM --platform=$BUILDPLATFORM golang:1.26.9-alpine AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/muster .

# muster-tether, for Settings > Phones > Reach from anywhere: a static musl binary
FROM --platform=$BUILDPLATFORM rust:1-alpine AS tether
ARG TARGETARCH
RUN apk add --no-cache musl-dev zig \
 && cargo install --locked cargo-zigbuild@0.23.4
WORKDIR /src
COPY tether/Cargo.toml tether/Cargo.lock ./
COPY tether/src ./src
RUN --mount=type=cache,target=/usr/local/cargo/registry,id=cargo-registry-$TARGETARCH \
    --mount=type=cache,target=/usr/local/cargo/git,id=cargo-git-$TARGETARCH \
    --mount=type=cache,target=/src/target,id=tether-$TARGETARCH \
    T=$([ "$TARGETARCH" = arm64 ] && echo aarch64 || echo x86_64)-unknown-linux-musl \
 && rustup target add $T \
 && cargo zigbuild --locked --release --target $T \
 && cp target/$T/release/muster-tether /muster-tether

FROM alpine:3.22
RUN mkdir -p /state /backups && chmod 777 /state /backups
COPY --from=build /out/muster /usr/local/bin/muster
COPY --from=tether /muster-tether /usr/local/bin/muster-tether
ENV MUSTER_ADDR=:39417 MUSTER_STATE=/state MUSTER_BACKUPS=/backups
EXPOSE 39417
# not root by default; compose sets the files' owner instead
USER 65532:65532
HEALTHCHECK --interval=30s --timeout=5s CMD ["muster", "healthcheck"]
ENTRYPOINT ["muster"]
