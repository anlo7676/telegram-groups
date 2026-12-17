FROM node:24-alpine AS frontend
WORKDIR /web
COPY web/package*.json ./
RUN npm ci --no-fund --no-audit
COPY web/ ./
RUN npm run build

FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
COPY internal ./internal
COPY migrations ./migrations
COPY cmd ./cmd
COPY --from=frontend /web/dist ./web/dist
RUN CGO_ENABLED=0 go build -mod=readonly -trimpath -ldflags="-s -w" -o /server ./cmd/server

FROM alpine:3.23
RUN apk add --no-cache ca-certificates tzdata
COPY --from=build /server /usr/local/bin/server
USER 65532:65532
EXPOSE 7100
ENTRYPOINT ["/usr/local/bin/server"]
CMD ["serve"]
