# syntax=docker/dockerfile:1.7
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/orders-api .

# Distroless, non-root, no shell: smallest attack surface for Trivy/Kyverno to enforce later.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/orders-api /orders-api
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/orders-api"]
