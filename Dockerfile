FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY main.go ./
COPY internal/ ./internal/
RUN CGO_ENABLED=0 go build -trimpath -o /durkleynmusic .

FROM alpine:3.23
RUN apk add --no-cache ca-certificates ffmpeg yt-dlp \
    && adduser -D -u 10001 bot
WORKDIR /app
RUN mkdir .cache data .tmp && chown bot:bot .cache data .tmp
COPY --from=build /durkleynmusic /usr/local/bin/durkleynmusic
USER bot
ENTRYPOINT ["/usr/local/bin/durkleynmusic"]
