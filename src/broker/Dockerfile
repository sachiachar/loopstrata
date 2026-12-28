# The identity broker's image. Build it from the folder src/, since its module uses two others there: docker build -f src/broker/Dockerfile src
# .github/workflows/images.yaml publishes it. The base images are those of src/controller/Dockerfile: change all three files together.
FROM --platform=$BUILDPLATFORM golang:1.27.5@sha256:3e9fdd830830e9c6005d172aefd8a14aa1fd193c9975c6cb244b7810173f6d1a AS build
WORKDIR /src
# First what says which modules it needs. Their download is then kept while only code changes.
COPY controller/go.mod controller/go.sum ./controller/
COPY requestid/go.mod ./requestid/
COPY broker/go.mod broker/go.sum ./broker/
WORKDIR /src/broker
RUN go mod download
COPY controller /src/controller
COPY requestid /src/requestid
COPY broker /src/broker
ARG TARGETOS TARGETARCH PROGRAM=identity-broker
# GOTOOLCHAIN=local: build with the Go of this image, and never download another that go.mod asks for.
RUN CGO_ENABLED=0 GOTOOLCHAIN=local GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -o /out/program "./cmd/$PROGRAM"

# No shell and no package manager. It has the system's certificate authorities.
FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
LABEL org.opencontainers.image.source="https://github.com/sachiachar/loopstrata" \
      org.opencontainers.image.licenses="Apache-2.0"
COPY --from=build /out/program /program
# The user that deployment.yaml expects. Its root filesystem can be read-only: the program writes no files.
USER 65532:65532
ENTRYPOINT ["/program"]
