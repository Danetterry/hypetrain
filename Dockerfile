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
RUN go test ./... && CGO_ENABLED=0 go build -o /hypetrain .

FROM gcr.io/distroless/static
COPY --from=api /hypetrain /hypetrain
EXPOSE 8080
ENTRYPOINT ["/hypetrain"]
