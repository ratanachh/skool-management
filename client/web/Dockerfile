# Stage 1: Build Stage
FROM golang:1.26.6-alpine AS builder

# Install build dependencies: make, git, nodejs, npm, yarn
RUN apk add --no-cache make git nodejs npm yarn

WORKDIR /app

# Copy go.mod and go.sum to cache Go dependencies
COPY go.mod go.sum ./
RUN go mod download

# Copy package.json to cache Javascript dependencies
COPY package.json ./
RUN yarn install

# Copy the remaining application source code
COPY . .

# Execute the complete build pipeline
# This runs: make vendor (copies HTMX/Alpine), templ generate, tailwind compile, and go build
RUN make build

# Stage 2: Production Final Image
FROM alpine:3.19

# Add tzdata and ca-certificates just in case the app needs to make external HTTPS calls or handle timezones
RUN apk add --no-cache tzdata ca-certificates

WORKDIR /app

# Copy the compiled Go binary from the builder stage
COPY --from=builder /app/bin/web .

# Copy the fully processed static assets (includes output.css and vendor JS)
COPY --from=builder /app/static ./static

# Expose the standard web port
EXPOSE 3000

# Run the application
CMD ["./web"]
