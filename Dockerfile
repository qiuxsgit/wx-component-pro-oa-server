FROM golang:1.25.7-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
ARG GOPROXY
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /out/oa-server ./cmd/server

FROM alpine:3.23
RUN apk add --no-cache ca-certificates
COPY --from=build /out/oa-server /usr/local/bin/oa-server
ENV GIN_MODE=release
EXPOSE 8084
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/oa-server"]
