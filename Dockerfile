# Build on the native builder platform, then cross-compile for the target.
FROM --platform=$BUILDPLATFORM golang:1.27.5 AS builder

# Set working directory
WORKDIR /app

# Download dependencies before copying source so Docker can reuse this layer.
COPY go.mod go.sum ./
RUN GOPROXY=direct go mod download

# Copy source code to container
COPY . .

# Build for the platform requested by BuildKit (amd64 or arm64).
ARG TARGETOS TARGETARCH
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} \
    go build -trimpath -ldflags="-s -w" -o /app/cmd/report/app ./cmd/report

# Use scratch as base image for minimal size
FROM scratch

# Copy built application from builder
COPY --from=builder /app/cmd/report/app /app

# Set entry point
ENTRYPOINT ["/app"]
