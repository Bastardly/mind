FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/mind ./cmd/mind

FROM gcr.io/distroless/static-debian12
WORKDIR /app
COPY --from=build /out/mind /usr/local/bin/mind
COPY docker/mind.toml /app/mind.toml
VOLUME ["/app/data", "/app/agents"]
EXPOSE 5179
ENTRYPOINT ["mind"]
CMD ["serve"]
