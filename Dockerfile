# Orpheus Docker image: the bot plus ffmpeg, yt-dlp, and Deno (SPEC §8 Setup, §9 Portability).
# Published to GHCR by scripts/docker-push.{sh,ps1}. Run: docker compose up -d (token in orpheus.env).

# --- Build the pure-Go binary for the target platform. ---
FROM --platform=$BUILDPLATFORM golang:1.26-bookworm AS build
ARG TARGETOS TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o /out/orpheus ./cmd/orpheus

# --- Fetch yt-dlp and verify it against the published checksums (SPEC §9 Supply chain). ---
FROM --platform=$BUILDPLATFORM debian:bookworm-slim AS ytdlp
ARG TARGETARCH
# Pin for a reproducible image: --build-arg YTDLP_VERSION=<release tag>. The bot updates yt-dlp at runtime anyway.
ARG YTDLP_VERSION=latest
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl && rm -rf /var/lib/apt/lists/*
WORKDIR /dl
RUN set -eu; \
    case "$TARGETARCH" in amd64) asset=yt-dlp_linux ;; arm64) asset=yt-dlp_linux_aarch64 ;; *) echo "unsupported arch $TARGETARCH"; exit 1 ;; esac; \
    if [ "$YTDLP_VERSION" = latest ]; then base=https://github.com/yt-dlp/yt-dlp/releases/latest/download; \
    else base="https://github.com/yt-dlp/yt-dlp/releases/download/$YTDLP_VERSION"; fi; \
    curl -fsSLO "$base/$asset"; \
    curl -fsSLO "$base/SHA2-256SUMS"; \
    grep " $asset\$" SHA2-256SUMS | sha256sum -c -; \
    mv "$asset" yt-dlp && chmod 755 yt-dlp

FROM denoland/deno:bin-2.9.8 AS deno

# --- Runtime. Deno and yt-dlp's standalone build need glibc, so not Alpine. ---
FROM debian:bookworm-slim
LABEL org.opencontainers.image.source=https://github.com/ogredforman/Orpheus
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates ffmpeg && rm -rf /var/lib/apt/lists/* \
    && useradd --system --uid 1000 --home-dir /data orpheus \
    && mkdir -p /data /opt/orpheus/tools && chown orpheus:orpheus /data /opt/orpheus/tools
COPY --from=deno /deno /usr/local/bin/deno
COPY --from=build /out/orpheus /usr/local/bin/orpheus
# yt-dlp lives in the tools dir, not on PATH, so the bot keeps it up to date itself
# (a PATH copy is left alone; SPEC §7.5 step 4).
COPY --from=ytdlp --chown=orpheus:orpheus /dl/yt-dlp /opt/orpheus/tools/yt-dlp
ENV ORPHEUS_DATA_DIR=/data ORPHEUS_TOOLS_DIR=/opt/orpheus/tools
USER orpheus
WORKDIR /data
VOLUME /data
ENTRYPOINT ["orpheus"]
