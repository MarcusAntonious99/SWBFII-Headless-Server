# syntax=docker/dockerfile:1
# The image holds no game files (PLT-4). The owner mounts a copy at /game.

FROM golang:1.27-bookworm AS go
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd cmd
COPY internal internal
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/ ./cmd/...

FROM ubuntu:24.04 AS plugin
RUN apt-get update && apt-get install -y --no-install-recommends gcc-mingw-w64-i686 make
COPY plugin /src
RUN make -C /src

FROM ubuntu:24.04
# The game is a 32-bit Windows program.
RUN dpkg --add-architecture i386 && apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates tini tzdata wine wine32:i386 wine64 \
 && rm -rf /var/lib/apt/lists/*
COPY --from=go /out/ /usr/local/bin/
COPY --from=plugin /src/build/dinput8.dll /opt/swbf/dinput8.dll
# Wine's own files stay in the container. They are made again in seconds, and
# Wine fails on folders whose ACL decides the permissions of new files, which
# TrueNAS datasets for SMB have.
RUN mkdir /data /game /wine && chown 568:568 /data /wine
ENV SWBF_DATA=/data SWBF_GAME=/game WINEPREFIX=/wine/prefix HOME=/data
# 568 is the "apps" user of TrueNAS.
USER 568:568
WORKDIR /data
VOLUME /data
HEALTHCHECK --interval=30s --timeout=6s --start-period=60s CMD ["swbfd", "health"]
ENTRYPOINT ["tini", "--", "swbfd"]
