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
COPY sqls/publication.sql sqls/fans.sql sqls/analytics.sql sqls/image-link.sql sqls/file-storage.sql sqls/draft-push.sql sqls/union-identity.sql sqls/operations.sql sqls/article-library.sql /app/sqls/
RUN chmod 0755 /app /app/sqls && chmod 0644 /app/sqls/*.sql
ENV GIN_MODE=release
EXPOSE 8084
USER 65532:65532
RUN for f in publication fans analytics image-link file-storage draft-push union-identity operations; do test -r "/app/sqls/$f.sql" || exit 1; done
ENTRYPOINT ["/usr/local/bin/oa-server"]
