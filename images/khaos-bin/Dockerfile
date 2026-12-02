# khaos-bin: only the khaos binary (static, at /khaos), built here so no host needs Go. The
# node manager and controller images copy it; 'make bin' extracts it.
#
# Build from the repository's top folder:
#   docker build -f images/khaos-bin/Dockerfile --build-arg VERSION=X.Y.Z -t khaos-bin .

ARG GO_IMAGE=golang:1.27.4-bookworm

FROM ${GO_IMAGE} AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd cmd
COPY internal internal
# the platform of the build by default; 'make bin' can ask for another
ARG GOOS=linux
ARG GOARCH=
ARG VERSION=0.0.0-dev
RUN CGO_ENABLED=0 GOOS="$GOOS" GOARCH="$GOARCH" go build -trimpath -buildvcs=false \
      -ldflags "-s -w -X github.com/nahojkap/khaos/internal/version.Version=$VERSION" \
      -o /khaos ./cmd/khaos

FROM scratch
COPY --from=build /khaos /khaos
ENTRYPOINT ["/khaos"]
