ARG GO_IMAGE=golang:1.25.11-bookworm
FROM ${GO_IMAGE} AS build

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
ARG TARGETOS=linux
ARG TARGETARCH=amd64
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/maricap ./cmd/maricap

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/maricap /usr/local/bin/maricap
USER nonroot
ENTRYPOINT ["/usr/local/bin/maricap"]
CMD ["serve", "--config", "/etc/maricap/maricap.yml"]
