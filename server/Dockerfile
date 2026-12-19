# syntax=docker/dockerfile:1
FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/cubby ./cmd/cubby

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/cubby /usr/local/bin/cubby
EXPOSE 8081
ENTRYPOINT ["/usr/local/bin/cubby"]
CMD ["serve", "--config", "/etc/cubby/config.yaml"]
