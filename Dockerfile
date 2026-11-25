# RACE=1 builds with Go's race detector (needs cgo, so a glibc base image).
ARG BASE=gcr.io/distroless/static:nonroot

# Build the manager binary
FROM golang:1.22 AS builder
ARG TARGETOS
ARG TARGETARCH
ARG RACE=0

WORKDIR /workspace
# Copy the Go module manifests and download dependencies first so this layer
# is cached unless go.mod/go.sum change.
COPY go.mod go.mod
COPY go.sum go.sum
RUN go mod download

# Copy the source
COPY cmd/ cmd/
COPY api/ api/
COPY internal/ internal/

# Build a static binary. CGO is disabled so the result runs on a distroless base.
RUN if [ "$RACE" = "1" ]; then \
      CGO_ENABLED=1 go build -race -o manager cmd/main.go; \
    else \
      CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH} go build -a -o manager cmd/main.go; \
    fi

# Use distroless as the minimal runtime base image.
FROM ${BASE}
WORKDIR /
COPY --from=builder /workspace/manager .
USER 65532:65532

ENTRYPOINT ["/manager"]
