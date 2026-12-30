# The Fractal server and worker, with the programs they run: ffmpeg, ffprobe,
# fpcalc and whisper.cpp's whisper-cli. Builds with BuildKit, for linux/amd64
# and linux/arm64:
#
#   docker buildx build --platform linux/amd64,linux/arm64 -t fractal .

# The web app and the binary are built on the build machine's own platform.
# The binary is marked as one in an image, so it reports new releases and never
# replaces itself: upgrading is pulling a newer image.
FROM --platform=$BUILDPLATFORM node:26-trixie-slim AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web ./
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.27.5-trixie AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd cmd
COPY internal internal
COPY --from=web /src/web/dist/browser/ internal/webui/dist/
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
    -ldflags "-s -w -X main.version=$VERSION -X github.com/ringmaster217/fractal/internal/update.packaging=container" \
    -o /out/fractal ./cmd/fractal

# whisper.cpp is built for the target platform, without the build machine's
# processor extensions.
FROM debian:trixie-slim AS whisper
ARG WHISPER_VERSION=1.9.5
ARG WHISPER_SHA256=ff1a9053feb509ff9d7729703355541ae9690073a6b1c40eb692c962e0dc1720
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates cmake curl g++ make
RUN curl -fsSL -o /tmp/whisper.tar.gz \
      "https://github.com/ggml-org/whisper.cpp/archive/refs/tags/v${WHISPER_VERSION}.tar.gz" \
    && echo "${WHISPER_SHA256}  /tmp/whisper.tar.gz" | sha256sum -c - \
    && mkdir /tmp/whisper && tar -xzf /tmp/whisper.tar.gz -C /tmp/whisper --strip-components=1 \
    && cmake -S /tmp/whisper -B /tmp/build -DCMAKE_BUILD_TYPE=Release -DBUILD_SHARED_LIBS=OFF \
      -DGGML_NATIVE=OFF -DWHISPER_BUILD_TESTS=OFF \
    && cmake --build /tmp/build --parallel "$(nproc)" --target whisper-cli

FROM debian:trixie-slim
# The VAAPI and Vulkan drivers are for AMD and Intel GPUs; NVIDIA's are put in
# by the NVIDIA container toolkit.
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl ffmpeg libchromaprint-tools \
      libgomp1 mesa-va-drivers mesa-vulkan-drivers \
    && if [ "$(dpkg --print-architecture)" = amd64 ]; then \
      apt-get install -y --no-install-recommends intel-media-va-driver libmfx-gen1.2; \
    fi \
    && rm -rf /var/lib/apt/lists/*
COPY --from=whisper /tmp/build/bin/whisper-cli /usr/local/bin/whisper-cli
COPY --from=build /out/fractal /usr/local/bin/fractal
# Named volumes mounted here are made with this user as their owner.
RUN useradd --uid 1000 --user-group --create-home fractal \
    && install -d -o fractal -g fractal /data /transcodes /media
USER fractal
ENV FRACTAL_DATA_DIR=/data \
    FRACTAL_BROWSE_ROOTS=/media:/transcodes \
    FRACTAL_MODELS_DIR=/data/models \
    FRACTAL_WORK_DIR=/data/work
EXPOSE 8080
ENTRYPOINT ["fractal"]
CMD ["serve"]
