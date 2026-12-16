# The test broker, its upstream and its agent: one image.
FROM --platform=$BUILDPLATFORM golang:1.27 AS build
WORKDIR /src
COPY go.mod *.go ./
ARG TARGETARCH
RUN CGO_ENABLED=0 GOARCH=$TARGETARCH go build -trimpath -o /broker .

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /broker /broker
ENTRYPOINT ["/broker"]
