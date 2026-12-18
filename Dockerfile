# syntax=docker/dockerfile:1

FROM golang:1.23-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/flagforge ./cmd/flagforge \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/flagbench ./cmd/flagbench

FROM alpine:3.20
RUN apk add --no-cache wget \
 && addgroup -S app && adduser -S -G app app \
 && mkdir -p /data && chown app:app /data
WORKDIR /app
COPY --from=build /out/flagforge /usr/local/bin/flagforge
COPY --from=build /out/flagbench /usr/local/bin/flagbench
USER app
EXPOSE 8080
ENV FLAGFORGE_ADDR=:8080 \
    FLAGFORGE_DATA=/data/flagforge.json
VOLUME ["/data"]
HEALTHCHECK --interval=10s --timeout=3s --start-period=3s --retries=3 \
  CMD wget -qO- http://127.0.0.1:8080/healthz >/dev/null || exit 1
ENTRYPOINT ["flagforge"]
CMD ["serve"]
