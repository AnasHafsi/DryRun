# syntax=docker/dockerfile:1
FROM golang:1 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /dryrun . \
    && mkdir -p /rootfs/data /rootfs/tmp && chown 1000:1000 /rootfs/data && chmod 1777 /rootfs/tmp

FROM scratch
LABEL org.opencontainers.image.source="https://github.com/AnasHafsi/DryRun" \
      org.opencontainers.image.description="DryRun: practice app for certification exams" \
      org.opencontainers.image.licenses="MIT"
COPY --from=build /rootfs/ /
COPY --from=build /dryrun /dryrun
ENV DATA_DIR=/data ADDR=:8000
USER 1000:1000
VOLUME /data
EXPOSE 8000
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 CMD ["/dryrun", "healthcheck"]
ENTRYPOINT ["/dryrun"]
