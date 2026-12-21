FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/newsroom ./cmd/newsroom

FROM alpine:3.22
RUN apk add --no-cache ca-certificates tzdata wget librsvg font-dejavu \
 && adduser -D -u 10001 newsroom \
 && mkdir -p /data/media && chown -R newsroom /data
COPY --from=build /out/newsroom /usr/local/bin/newsroom
USER newsroom
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --retries=3 CMD wget -qO- http://127.0.0.1:8080/healthz || exit 1
ENTRYPOINT ["newsroom"]
CMD ["serve"]
