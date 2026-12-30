# The machine that builds compiles for the other processors as well, so an image
# for arm64 needs no emulation on amd64.
FROM --platform=$BUILDPLATFORM golang:1.27 AS build
WORKDIR /src
COPY go.mod *.go ./
COPY internal internal
ARG TARGETOS TARGETARCH VERSION=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o /mushop-api .

# No shell and no tools: the program, and the list of certificate authorities,
# without which it could not check any https address.
FROM scratch
ARG VERSION=dev
LABEL org.opencontainers.image.title="mushop-api" \
      org.opencontainers.image.description="The shop behind the MuShop storefront: a whole demo shop with sample data in one program" \
      org.opencontainers.image.source="https://github.com/junior/mushop-api" \
      org.opencontainers.image.version="$VERSION" \
      org.opencontainers.image.licenses="Apache-2.0"
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY LICENSE /licenses/mushop-api
# Parts of Go are in the program, and its license asks for this copy.
COPY --from=build /usr/local/go/LICENSE /licenses/go
COPY --from=build /mushop-api /
USER 65532:65532
# 8080 is for everybody, 8081 for health and metrics. Without these two settings
# only the container itself could reach them.
ENV MUSHOP_LISTEN=:8080 MUSHOP_OPS_LISTEN=:8081
EXPOSE 8080 8081
ENTRYPOINT ["/mushop-api"]
