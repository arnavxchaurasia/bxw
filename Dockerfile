FROM golang:1.26-bookworm AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -o /out/bxw .

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends \
    chromium ca-certificates tzdata \
 && rm -rf /var/lib/apt/lists/*
COPY --from=builder /out/bxw /usr/local/bin/bxw
ENV PORT=8080 \
    BXW_DEV_MODE=1
EXPOSE 8080
CMD ["bxw", "cron", "daemon", "--addr", ":8080"]
