# syntax=docker/dockerfile:1

FROM golang:1.26-alpine AS build

ARG VERSION=dev
ARG COMMIT=none
ARG DATE=unknown
ARG GOPROXY=https://goproxy.cn,https://proxy.golang.org,direct

ENV CGO_ENABLED=0 \
    GOOS=linux \
    GOPROXY=${GOPROXY}

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .

RUN go build -trimpath -ldflags "-s -w \
      -X github.com/zzhkhyl/ricoh-exporter/internal/version.Version=${VERSION} \
      -X github.com/zzhkhyl/ricoh-exporter/internal/version.Commit=${COMMIT} \
      -X github.com/zzhkhyl/ricoh-exporter/internal/version.Date=${DATE}" \
    -o /out/ricoh-exporter ./cmd/ricoh-exporter

# Static Go binary: no libc, no CA bundle required (SNMP/PJL/HTTP only).
FROM scratch
COPY --from=build /out/ricoh-exporter /ricoh-exporter
USER 65532:65532
EXPOSE 9109
ENTRYPOINT ["/ricoh-exporter"]
