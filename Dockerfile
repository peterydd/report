# Use official Go base image
FROM golang:1.27.5 as builder

# Enable Go modules
ENV GO111MODULE=on \
    GOPROXY=https://goproxy.io,direct

# Set working directory
WORKDIR /app

# Copy source code to container
COPY . .

# Build for the platform requested by BuildKit (amd64 or arm64).
ARG TARGETARCH
RUN cd ./cmd/report && CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH:-amd64} go build -o app

# Use scratch as base image for minimal size
FROM scratch

# Copy built application from builder
COPY --from=builder /app/cmd/report/app /app

# Set entry point
ENTRYPOINT ["/app"]
