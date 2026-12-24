# syntax=docker/dockerfile:1.7

# Build stage
FROM golang:1.27-alpine AS builder
WORKDIR /app

RUN go install github.com/tdewolff/minify/v2/cmd/minify@v2.24.13

COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download

COPY . .
RUN minify -o ./site_min.css ./site.css && \
    minify -o ./base_photo_min.css ./base_photo.css && \
    minify -o ./base_min.css ./base.css

RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -ldflags="-s -w" -o toomorephotos .

# Runtime stage
FROM alpine:3.23
WORKDIR /app

RUN apk add --no-cache ca-certificates wget && \
    adduser -D -u 10001 app

COPY --from=builder --chown=app:app /app/toomorephotos \
                                    /app/base.htm \
                                    /app/index.htm \
                                    /app/photo.htm \
                                    /app/list.htm \
                                    /app/cards.htm \
                                    /app/picks.htm \
                                    /app/picks.list \
                                    /app/sitemap.htm \
                                    /app/site_min.css \
                                    /app/base_min.css \
                                    /app/base_photo_min.css \
                                    /app/favicon.ico \
                                    ./

RUN echo -e "User-agent: *\nAllow: /" > robots.txt && \
    echo "photo" > tags.txt && \
    chown app:app robots.txt tags.txt
# tags.txt: provide via volume (./tags.txt) or it will use default

USER app
EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=3s --start-period=5s \
    CMD wget -qO- http://localhost:8080/health || exit 1

CMD ["./toomorephotos", "-p", ":8080"]
