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

FROM alpine:3.22
RUN mkdir -p /state /backups && chmod 777 /state /backups
COPY --from=build /out/muster /usr/local/bin/muster
ENV MUSTER_ADDR=:39417 MUSTER_STATE=/state MUSTER_BACKUPS=/backups
EXPOSE 39417
# not root by default; compose sets the files' owner instead
USER 65532:65532
HEALTHCHECK --interval=30s --timeout=5s CMD ["muster", "healthcheck"]
ENTRYPOINT ["muster"]
