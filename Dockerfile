# Omi: one container, one Go binary, SQLite and kept audio in /data.
# cgo for libopus (the pendant's Opus is CELT mode, which needs the real decoder).
FROM golang:1.24.9-alpine AS build
RUN apk add --no-cache gcc musl-dev opus-dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
ENV CGO_ENABLED=1
RUN go build -trimpath -ldflags="-s -w" -o /out/omi ./cmd/omi

FROM alpine:3.22
RUN apk add --no-cache ca-certificates tzdata opus \
 && adduser -D -H -u 10001 omi && mkdir -p /data && chown omi:omi /data
COPY --from=build /out/omi /omi
USER omi
ENV OMI_DATA=/data OMI_ADDR=:8125
EXPOSE 8125
HEALTHCHECK --interval=30s --timeout=5s CMD wget -qO- http://127.0.0.1:8125/healthz || exit 1
ENTRYPOINT ["/omi"]
CMD ["serve"]
