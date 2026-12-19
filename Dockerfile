FROM golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY main.go ./
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/xunji-mcp . && mkdir -p /out/data

FROM scratch
LABEL org.opencontainers.image.source="https://github.com/orangeboyChen/xunji-mcp"
LABEL org.opencontainers.image.description="Self-hosted Xunji MCP server for ChatGPT"
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/xunji-mcp /xunji-mcp
COPY --from=build --chown=65532:65532 /out/data/ /data/
ENV DATA_DIR=/data
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/xunji-mcp"]
