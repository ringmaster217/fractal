# Fractal

A self-hosted media server for your films and TV shows. It catalogs them, looks up titles, artwork and cast, makes streaming copies ahead of time, and plays them in a web browser, keeping track of where each person is.

Fractal does not transcode while you watch. A title is playable once it has been transcoded, on the server or on other machines you add as workers. In return, playing costs the server very little.

It is one program, `fractal`, which serves the web app and the API and keeps everything in SQLite. It needs no database server, search service or reverse proxy.

Fractal has not had a release yet. Back up before you upgrade.

- [Install with Docker](#install-with-docker)
- [Your first video](#your-first-video)
- [Naming your files](#naming-your-files)
- [Install without Docker](#install-without-docker)
- [Configuration](#configuration)
- [Hardware acceleration](#hardware-acceleration)
- [Workers on other machines](#workers-on-other-machines)
- [Transcription and whisper models](#transcription-and-whisper-models)
- [Reverse proxies and HTTPS](#reverse-proxies-and-https)
- [Backup and moving](#backup-and-moving)
- [Upgrades](#upgrades)
- [Development](#development)

## Install with Docker

You need Git, and Docker with its Compose and Buildx plugins. The image holds everything else: ffmpeg, whisper.cpp and `fpcalc`. It builds for amd64 and arm64.

```sh
git clone https://github.com/ringmaster217/fractal.git
cd fractal
export MEDIA_DIR=/path/to/your/media        # an absolute path
export FRACTAL_VERSION=$(git describe --tags --always)
docker compose -f deploy/compose.yaml up -d --build
```

The first build takes some minutes. Then open <http://localhost:8080>, or the machine's address from another one.

The server sees your media at `/media`, read-only, and writes transcoded copies to `/transcodes`, a Docker volume. It runs as user 1000, which must be able to read your media. To keep the copies on a disk of your choosing, replace the `transcodes` volume in [`deploy/compose.yaml`](deploy/compose.yaml) with a folder that user 1000 owns:

```sh
sudo install -d -o 1000 -g 1000 /mnt/big/fractal-transcodes
```

```yaml
      - /mnt/big/fractal-transcodes:/transcodes
```

Compose reads `MEDIA_DIR` each time, so put it in a file named `.env` beside `deploy/compose.yaml` rather than exporting it again.

## Your first video

1. **Create the owner account.** The first page asks for a server name, a user name and a password.
2. **Enter a TMDB key** for titles, artwork and cast. Make a free account at [themoviedb.org](https://www.themoviedb.org/), then copy the API key or the read access token from *Settings > API*. You can skip this, and add the key later under *Admin > Server Settings*.
3. **Add a storage location**, where transcoded copies go: name it, and give `/transcodes` as the folder.
4. **Add a library**: choose films or TV shows, name it, and give a folder under `/media`, such as `/media/films`. It is scanned at once.
5. Open **Movies** and a title, choose **Transcode**, then **Queue**. **Jobs** shows the progress. A film takes a good part of its running time on a processor, far less on a [GPU](#hardware-acceleration).
6. When the job is done, press **Play** on the title's page.

A show's page has **Transcode all** and **Transcode season**. More libraries are added under *Admin > Libraries*, and people under *Admin > Users*: a member may watch and queue transcodes, a guest may only watch.

## Naming your files

A scan reads names like these:

```
films/
  Alien (1979).mkv
  Arrival (2016)/Arrival (2016).mkv
  Brazil (1985) {tmdb-68}.mkv          # an ID settles which film is meant
  Brazil (1985) {tmdb-68}.en.srt       # subtitles beside a video are imported
tv/
  Severance/Season 01/Severance - S01E01.mkv
  Severance/Season 01/Severance - S01E02.en.sdh.srt
  Doctor Who (2005)/Season 00/Doctor Who - S00E01.mkv    # specials are season 0
```

A library holds films or shows, not both, and may have several folders. When several films share a name, Fractal goes by how long your file runs and how well known each film is, so a year in the filename is still the surest way. If it cannot tell, the film stays unmatched and the server log lists the candidates with their TMDB IDs. If a title is matched to the wrong one on TMDB, open it, choose *More actions > Edit metadata*, put in the right TMDB ID and save, then choose *Refresh metadata*.

## Install without Docker

The server needs `ffmpeg` and `ffprobe` (7 or newer). Intro detection needs `fpcalc` (Chromaprint), and transcription needs `whisper-cli` ([whisper.cpp](https://github.com/ggml-org/whisper.cpp)); without them, those are not offered.

Release archives hold the `fractal` binary for Linux (`.tar.gz`) and Windows (`.zip`), on amd64 and arm64. To build it yourself you need Go 1.27.5 or newer and Node 26:

```sh
make build          # writes bin/fractal, with the web app inside
./bin/fractal serve --browse-roots /srv/media:/srv/transcodes --data-dir /var/lib/fractal
```

`--browse-roots` names the folders the server may use. Without it there is nothing to add as a library.

A systemd unit, `/etc/systemd/system/fractal.service`:

```ini
[Unit]
Description=Fractal media server
After=network-online.target
Wants=network-online.target

[Service]
User=fractal
ExecStart=/usr/local/bin/fractal serve
Environment=FRACTAL_DATA_DIR=/var/lib/fractal
Environment=FRACTAL_BROWSE_ROOTS=/srv/media:/srv/transcodes
StateDirectory=fractal
Restart=on-failure

[Install]
WantedBy=multi-user.target
```

### Windows

Unzip the release and put the programs above on your `PATH`, or name them with `--ffmpeg-path` and the flags like it. Then, in PowerShell:

```powershell
.\fractal.exe serve --browse-roots "D:\Media;E:\Transcodes"
```

`--browse-roots` is separated by `;` on Windows, and the data goes in `%LOCALAPPDATA%\fractal` unless `--data-dir` says otherwise. The program does not install itself as a service. The Windows build is checked only for starting up, so expect rough edges and please report them.

## Configuration

Most settings are in the web app, under *Admin > Server Settings*. What the program needs before it can start is given by flag or environment variable; a flag wins. `fractal serve -h` and `fractal worker -h` list them.

### Server

| Variable | Flag | Default | |
| --- | --- | --- | --- |
| `FRACTAL_LISTEN` | `--listen` | `:8080` | Address to listen on. |
| `FRACTAL_DATA_DIR` | `--data-dir` | `~/.local/share/fractal`, on Windows `%LOCALAPPDATA%\fractal` | Database, artwork, subtitles, logs. |
| `FRACTAL_BROWSE_ROOTS` | `--browse-roots` | none | Folders the server may use, separated by `:` (`;` on Windows). |
| `FRACTAL_TRUSTED_PROXIES` | `--trusted-proxies` | none | Proxies whose `X-Forwarded-*` headers are believed. |
| `FRACTAL_CORS_ORIGINS` | `--cors-origins` | same origin | Other web origins that may call the API. |
| `FRACTAL_MODELS_DIR` | `--models-dir` | `<data dir>/models` | whisper.cpp models of the built-in worker. |
| `FRACTAL_FFMPEG_PATH` | `--ffmpeg-path` | `ffmpeg` | |
| `FRACTAL_FFPROBE_PATH` | `--ffprobe-path` | `ffprobe` | |
| `FRACTAL_FPCALC_PATH` | `--fpcalc-path` | `fpcalc` | |
| `FRACTAL_WHISPER_CLI_PATH` | `--whisper-cli-path` | `whisper-cli` | |
| `FRACTAL_EVENT_CONNECTIONS` | `--event-connections` | `200` | Most live-update connections. |
| `FRACTAL_EVENT_CONNECTIONS_PER_USER` | `--event-connections-per-user` | `10` | |
| `FRACTAL_LOG_LEVEL` | `--log-level` | `info` | `debug`, `info`, `warn` or `error`. |
| `FRACTAL_LOG_FORMAT` | `--log-format` | `text` | `text` or `json`. |
| `FRACTAL_TMDB_URL`, `FRACTAL_TMDB_IMAGE_URL` | `--tmdb-url`, `--tmdb-image-url` | themoviedb.org | For a mirror of TMDB. |

`GET /healthz` answers when the process is up, and `GET /readyz` when it can serve.

### Worker

| Variable | Flag | Default | |
| --- | --- | --- | --- |
| `FRACTAL_SERVER` | `--server` | required | The server's address. |
| `FRACTAL_TOKEN`, `FRACTAL_TOKEN_FILE` | `--token`, `--token-file` | required | Registration or enrollment token. |
| `FRACTAL_MAX_TASKS` | `--max-tasks` | `1` | Tasks run at once. |
| `FRACTAL_WORK_DIR` | `--work-dir` | `~/.cache/fractal-worker`, on Windows `%LOCALAPPDATA%\fractal-worker` | Downloads and work in progress. |
| `FRACTAL_CACHE_SIZE` | `--cache-size` | 50 GiB, in bytes | Downloaded sources kept. |
| `FRACTAL_MODELS_DIR` | `--models-dir` | `<work dir>/models` | whisper.cpp models. |
| `FRACTAL_NAME` | `--name` | host name | Name of a pool's worker. |
| `FRACTAL_TAKEOVER` | `--takeover` | off | Replace a session the server thinks is alive. |
| `FRACTAL_VAAPI_DEVICE` | `--vaapi-device` | `/dev/dri/renderD128` | |

The program paths and log settings are the server's.

## Hardware acceleration

Fractal transcodes in software until told otherwise. Give the server or worker a GPU, then set *Admin > Server Settings > Transcoding > Use of hardware* to **Hardware where there is some**. *Jobs > Capabilities* shows what each worker found, which it works out by encoding and decoding a test picture.

**AMD and Intel (VAAPI, Quick Sync).** Pass the render device to the container, with the group that owns it: uncomment `devices` and `group_add` in [`deploy/compose.yaml`](deploy/compose.yaml), using the number from `stat -c %g /dev/dri/renderD128`. Without Docker, add the server's user to the `render` group and install your GPU's VAAPI driver. With several GPUs, name one under *Device of the built-in worker*.

**NVIDIA (NVENC).** Install the driver and the [NVIDIA Container Toolkit](https://docs.nvidia.com/datacenter/cloud-native/container-toolkit/latest/install-guide.html), then give the container the GPU, as the worker in [`deploy/compose.gpu-worker.yaml`](deploy/compose.gpu-worker.yaml) does: the `deploy` section and `NVIDIA_DRIVER_CAPABILITIES`.

VAAPI has been tested on AMD. NVENC and Quick Sync have not been tried on real hardware yet: if a job fails on them, *Fall back to software* (on by default) keeps work moving, and the task's log says what ffmpeg objected to.

## Workers on other machines

A worker is `fractal worker`, running anywhere that can reach the server over HTTP. It shares no disk with the server: it downloads the source, works on it and uploads the result. The server runs a worker of its own as well, which *Server Settings > Workers* turns off.

**One machine** (a GPU box, say): *Jobs > Workers > Add worker*, and copy the registration token.

```sh
export FRACTAL_SERVER=http://server-address:8080
export FRACTAL_WORKER_TOKEN=the-token
docker compose -f deploy/compose.gpu-worker.yaml --profile worker up -d --build worker
```

Without Docker: `FRACTAL_TOKEN=the-token fractal worker --server http://server-address:8080`.

**Many alike** (Kubernetes, or a group of containers): *Jobs > Worker Pools > Add pool* gives one enrollment token that they all register with, and they are forgotten when they go. See [`deploy/kubernetes/worker.yaml`](deploy/kubernetes/worker.yaml).

Run workers of the same version as the server. Over an untrusted network, give them an `https://` address.

## Transcription and whisper models

Fractal can write a transcript of the speech in a title, make subtitles from it, and line up existing subtitles with it. It needs a whisper.cpp model, which is not in the image. The default setting is `base`; add a voice activity model too, which keeps whisper from inventing lines during silence:

```sh
docker compose -f deploy/compose.yaml exec fractal sh -c '
  mkdir -p /data/models && cd /data/models &&
  curl -fLO https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-base.bin &&
  curl -fLO https://huggingface.co/ggml-org/whisper-vad/resolve/main/ggml-silero-v5.1.2.bin'
docker compose -f deploy/compose.yaml restart
```

Workers look for models when they start, so restart them after adding one. Then use **Transcribe** on a title's page, or tick it when queueing a transcode.

Other models are at [ggerganov/whisper.cpp](https://huggingface.co/ggerganov/whisper.cpp): save `ggml-{name}.bin` in the same folder and choose the name under *Server Settings > Transcription*. Larger models are more accurate and slower; `large-v3-turbo` (1.6 GB) is a good one if you can wait. A remote worker keeps its models in its own `models` folder.

The image's `whisper-cli` runs on the processor. For a GPU, build whisper.cpp with CUDA or Vulkan on the worker and point `FRACTAL_WHISPER_CLI_PATH` at it.

## Reverse proxies and HTTPS

Put HTTPS in front of Fractal before reaching it from outside your network: passwords and tokens cross it. Fractal does not do TLS itself. Serve it at the root of its own host name; a path such as `/fractal/` does not work.

With [Caddy](https://caddyserver.com/):

```
media.example.com {
    reverse_proxy 127.0.0.1:8080
}
```

With nginx:

```nginx
map $http_upgrade $connection_upgrade {
    default upgrade;
    ''      close;
}

server {
    listen 443 ssl;
    server_name media.example.com;
    ssl_certificate     /etc/ssl/media.example.com.crt;
    ssl_certificate_key /etc/ssl/media.example.com.key;

    # Workers upload what they have transcoded, which is large.
    client_max_body_size 0;

    # Addresses of video and pictures carry short-lived tokens: keep them out
    # of the logs.
    access_log off;

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        # Live updates use a WebSocket.
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $connection_upgrade;
        proxy_request_buffering off;
        proxy_buffering off;
        proxy_read_timeout 1h;
    }
}
```

Set `FRACTAL_TRUSTED_PROXIES` to the proxy's address, so that sessions and the sign-in limit see the viewer's address and not the proxy's. For a proxy on the Docker host, that is the Docker network's gateway, such as `172.16.0.0/12`. Trust only addresses that nothing else can send from.

## Backup and moving

Back up the **data directory**: the database, artwork, uploaded subtitles and settings. Transcoded copies can be made again, though that takes time. Your media is never changed.

Stop the server first, so that the database is whole:

```sh
docker compose -f deploy/compose.yaml stop
docker run --rm -v fractal_data:/data -v "$PWD":/backup debian:trixie-slim \
  tar -C /data --exclude=./models -czf /backup/fractal-data.tar.gz .
docker compose -f deploy/compose.yaml start
```

To restore, stop the server and unpack the archive into an empty data directory. The backup holds password hashes and keys: guard it.

To **move to another server**, use *Admin > Export / Import* instead, which works across machines whose folders differ:

1. On the old server, make an export. Tick *Include passwords and keys* to bring those.
2. On the new server, set up an owner, add storage and libraries, and let the scans finish.
3. Copy the archive to a folder the new server may use, and check it under *Export / Import*. Watch history and subtitles are matched to files by their path within a library.
4. Accounts are not matched by name. Where the check shows a user as *Left out*, such as the old owner, say who they are here, check again, and import.

Transcoded copies are not exported: queue them again.

## Upgrades

Back up, then:

```sh
git pull
export FRACTAL_VERSION=$(git describe --tags --always)
docker compose -f deploy/compose.yaml up -d --build
```

The database is migrated when the server starts. There is no way back down: to return to an older version, restore the backup made before the upgrade. Upgrade your workers at the same time.

## Development

`make check` runs the linters and tests and builds; `make dev` runs the server with the Angular dev server; `make e2e` runs the end-to-end tests. See [CLAUDE.md](CLAUDE.md) for the layout, [docs/media-server-api-design.md](docs/media-server-api-design.md) for the API, and [docs/load-test.md](docs/load-test.md) for load test results.
