FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY main.go ./
COPY internal/ ./internal/
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-X github.com/pifagor4ikh/DURKLEYNmusic/internal/release.ReadyFile=/app/.tmp/ready" -o /durkleynmusic .

FROM alpine:3.25
RUN apk add --no-cache ca-certificates ffmpeg \
    && adduser -D -u 10001 bot
WORKDIR /app
RUN mkdir .cache data .tmp && chown bot:bot .cache data .tmp
COPY --from=build /durkleynmusic /usr/local/bin/durkleynmusic
COPY LICENSE NOTICE THIRD_PARTY_NOTICES.txt /usr/share/doc/durkleynmusic/
USER bot
HEALTHCHECK --interval=30s --start-period=45s --start-interval=2s --timeout=3s --retries=2 CMD test -f /app/.tmp/ready
ENTRYPOINT ["/usr/local/bin/durkleynmusic"]
