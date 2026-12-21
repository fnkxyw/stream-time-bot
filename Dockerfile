FROM golang:1.26-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
RUN CGO_ENABLED=1 go test ./... && CGO_ENABLED=1 go build -trimpath -o /stream-time-bot .

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates \
    && rm -rf /var/lib/apt/lists/* && mkdir /data && chown 10001:10001 /data
COPY --from=build /stream-time-bot /usr/local/bin/stream-time-bot
ENV DB_PATH=/data/streams.db
USER 10001:10001
ENTRYPOINT ["/usr/local/bin/stream-time-bot"]
