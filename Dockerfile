# syntax=docker/dockerfile:1
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /fivenines-relay ./cmd/fivenines-relay

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /fivenines-relay /fivenines-relay
EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/fivenines-relay"]
