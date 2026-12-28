# Gather's source, at the version go.mod requires. Its built frontend isn't in
# the module, so it is built here from the same release as the backend.
FROM golang:1.27-alpine AS modules
RUN apk add --no-cache gcc musl-dev libwebp-dev
WORKDIR /build
COPY go.mod go.sum ./
RUN go mod download
RUN cp -r "$(go list -m -f '{{.Dir}}' github.com/grantstephens/gather)/frontend" /frontend && chmod -R u+w /frontend

FROM --platform=$BUILDPLATFORM node:26-alpine AS frontend
COPY --from=modules /frontend /frontend
WORKDIR /frontend
RUN npm ci && npm run build

FROM modules AS builder
COPY . .
RUN CGO_ENABLED=1 go build -ldflags="-s -w" -o /gatherhost .

FROM alpine:latest
RUN apk add --no-cache libwebp ca-certificates tzdata \
    && adduser -D -u 1000 gather \
    && mkdir /data && chown gather /data
COPY --from=builder /gatherhost /app/gatherhost
COPY --from=frontend /frontend/dist /app/frontend
USER gather
VOLUME /data
EXPOSE 8090
HEALTHCHECK --interval=30s --timeout=3s --start-period=60s --retries=3 \
    CMD wget --no-verbose --tries=1 -O /dev/null http://127.0.0.1:8090/healthz || exit 1
ENTRYPOINT ["/app/gatherhost", "-addr", "0.0.0.0:8090", "-data", "/data", "-frontend", "/app/frontend", "-scheme", "https", "-public-port", ""]
