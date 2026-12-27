FROM node:22-alpine AS ui
WORKDIR /src/frontend
COPY frontend/package*.json ./
RUN npm ci
COPY frontend/ ./
# vite writes the bundle to ../backend/web
RUN npm run build

FROM golang:1.25-alpine AS api
WORKDIR /src/backend
COPY backend/ ./
COPY --from=ui /src/backend/web ./web
ARG HYPETRAIN_GIT_SHA=unknown
RUN set -eu; revision=unknown; \
    if printf '%s' "$HYPETRAIN_GIT_SHA" | grep -Eq '^[a-f0-9]{7,40}$'; then revision="$HYPETRAIN_GIT_SHA"; fi; \
    go test ./... && CGO_ENABLED=0 go build -ldflags "-X main.buildVersion=$revision" -o /hypetrain .

FROM gcr.io/distroless/static
COPY --from=api /hypetrain /hypetrain
EXPOSE 8080
ENTRYPOINT ["/hypetrain"]
