FROM golang:1.25.7-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
ARG GOPROXY
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /out/oa-server ./cmd/server \
 && CGO_ENABLED=0 go build -trimpath -o /out/execute-sql ./cmd/execute-sql \
 && CGO_ENABLED=0 go build -trimpath -o /out/migrate-operations ./cmd/migrate-operations

FROM alpine:3.23
RUN apk add --no-cache ca-certificates
COPY --from=build /out/ /usr/local/bin/
COPY --chmod=0644 sqls/publication.sql sqls/fans.sql sqls/analytics.sql /app/sqls/
ENV GIN_MODE=release
EXPOSE 8084
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/oa-server"]
