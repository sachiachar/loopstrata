# The controller's image, and with --build-arg PROGRAM=reader the reader's. .github/workflows/images.yaml publishes both.
# Keep the Go version equal to go-version in .github/workflows/checks.yaml. go.mod names only the lowest version.
FROM --platform=$BUILDPLATFORM golang:1.27.5@sha256:4e7a11d248b16260caa034237b6215aeafa85cb8014fd8617b09f3456fd332ad AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG TARGETOS TARGETARCH PROGRAM=controller
# GOTOOLCHAIN=local: build with the Go of this image, and never download another that go.mod asks for.
RUN CGO_ENABLED=0 GOTOOLCHAIN=local GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -o /out/program "./cmd/$PROGRAM"

# No shell and no package manager. It has the system's certificate authorities, which the controller and the reader trust.
FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
LABEL org.opencontainers.image.source="https://github.com/sachiachar/loopstrata" \
      org.opencontainers.image.licenses="Apache-2.0"
COPY --from=build /out/program /program
# The user that deployment.yaml expects. Its root filesystem can be read-only: the program writes no files.
USER 65532:65532
ENTRYPOINT ["/program"]
