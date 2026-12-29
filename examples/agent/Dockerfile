# To build it by hand, from the top folder of the repository:
#   docker build -f examples/agent/Dockerfile .
FROM --platform=$BUILDPLATFORM golang:1.27 AS build
WORKDIR /src
COPY go.mod ./
COPY examples/agent examples/agent
ARG TARGETOS TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w" -o /agent ./examples/agent

# No shell and no tools: the program, and the list of certificate authorities,
# without which it could not check the https address of a model.
FROM scratch
ARG VERSION=dev
LABEL org.opencontainers.image.title="mushop-agent" \
      org.opencontainers.image.description="An example of an AI agent that answers in the chat of MuShop" \
      org.opencontainers.image.source="https://github.com/junior/mushop-api" \
      org.opencontainers.image.version="$VERSION" \
      org.opencontainers.image.licenses="Apache-2.0"
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY LICENSE /licenses/mushop-api
# Parts of Go are in the program, and its license asks for this copy.
COPY --from=build /usr/local/go/LICENSE /licenses/go
COPY --from=build /agent /
USER 65532:65532
# For the shop in the same network, or for the agent if this is the door. Neither
# knows a sign-in, so do not publish this port.
ENV AGENT_LISTEN=:8090
EXPOSE 8090
ENTRYPOINT ["/agent"]
