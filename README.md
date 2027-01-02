# Fractal

A self-hosted media server for your films and TV shows. It catalogs them, looks up titles, artwork and cast, makes streaming copies ahead of time, and plays them in a web browser, keeping track of where each person is.

Fractal does not transcode while you watch. A title is playable once it has been transcoded, on the server or on other machines you add as workers. In return, playing costs the server very little.

It is one program, `fractal`, which serves the web app and the API and keeps everything in SQLite. It needs no database server, search service or reverse proxy.

Fractal is young: keep a backup.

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
- [Updates](#updates)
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

### Profiles

A new server makes H.264 copies at 1080p, 720p and 480p, and AAC audio in stereo and, for tracks that have it, 5.1. *Jobs > Transcode Profiles* has more, turned off: 4K H.264, and ladders of 4K, 1080p, 720p and 480p in HEVC, HEVC HDR and AV1 HDR. Enable one and new jobs include it. A copy that would add nothing is skipped: one larger than the source (480p is always made), an HDR one of a source that is not HDR, and surround of a stereo track. A profile's video bitrate is a ceiling for good sources: a source with a lower bitrate gets a lower one to match, allowing for the codecs, so its copies are not padded out.

The AV1 profiles need an ffmpeg with an AV1 encoder (`libsvtav1` or `libaom-av1`), or a GPU that encodes AV1. 4K, HEVC and AV1 take much longer to encode and more disk, and not every browser plays HEVC or AV1.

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

### As a service on Linux

To have the server or a worker start with the machine, install it as a systemd service, giving `service install` the flags you would give `serve` or `worker`:

```sh
sudo ./fractal service install serve --browse-roots /srv/media:/srv/transcodes
sudo ./fractal service start serve

sudo ./fractal service install worker --server http://server-address:8080 --token the-token
sudo ./fractal service start worker
```

`service stop`, `service status` and `service uninstall` take `serve` or `worker` too. Uninstalling keeps the data and the user. To change the flags, uninstall and install again. Run these with the program you downloaded, not the service's copy: the service may change its copy, so do not run that one with `sudo`.

| | Server | Worker |
|---|---|---|
| Unit | `fractal.service` | `fractal-worker.service` |
| Runs as | the user `fractal` | the user `fractal-worker` |
| Program (a copy, which updates itself) | `/opt/fractal/server` | `/opt/fractal/worker` |
| Data | `/var/lib/fractal` | `/var/lib/fractal-worker` |
| Log | `journalctl -u fractal` | `journalctl -u fractal-worker` |

- **Media folders** must be readable by the service's user, and storage locations writable by it. Install warns of folders it cannot read. Give a group the user belongs to access (`sudo usermod -aG media fractal`, then restart), or run the service as a user who has it already with `--user NAME`.
- **Environment variables** of your shell do not reach a service: pass flags.
- **The firewall** is left as it is. Open the server's port, 8080, if you have one.
- **Data you already have** from running `fractal serve` yourself is not moved. Stop it and, before installing, run `sudo cp -a ~/.local/share/fractal /var/lib/fractal`.
- **A unit you wrote yourself** under the same name must be disabled and removed first.

### Windows

Unzip the release and put the programs above on your `PATH`, or name them with `--ffmpeg-path` and the flags like it. Then, in PowerShell:

```powershell
.\fractal.exe serve --browse-roots "D:\Media;E:\Transcodes"
```

`--browse-roots` is separated by `;` on Windows, and the data goes in `%LOCALAPPDATA%\fractal` unless `--data-dir` says otherwise. The Windows build is checked much less than the Linux one, so expect rough edges and please report them.

#### As a service

To have the server or a worker start with Windows, with nobody signed in, install it as a service from an elevated (Administrator) PowerShell, giving `service install` the flags you would give `serve` or `worker`:

```powershell
.\fractal.exe service install serve --browse-roots "D:\Media;E:\Transcodes"
.\fractal.exe service start serve

.\fractal.exe service install worker --server http://server-address:8080 --token the-token
.\fractal.exe service start worker
```

`service stop`, `service status` and `service uninstall` take `serve` or `worker` too. Uninstalling keeps the data. To change the flags, uninstall and install again. Run these with the program you downloaded, not the service's copy.

| | Server | Worker |
|---|---|---|
| Service name | `fractal` | `fractal-worker` |
| Runs as | `NT SERVICE\fractal` | `NT SERVICE\fractal-worker` |
| Program (a copy, which updates itself) | `%ProgramFiles%\Fractal\server` | `%ProgramFiles%\Fractal\worker` |
| Data | `%ProgramData%\fractal` | `%ProgramData%\fractal-worker` |
| Log | `logs\fractal.log` in the data folder | `logs\fractal-worker.log` in the data folder |

The service is restarted if it fails. Its data folder is closed to everyone but the service and administrators.

- **ffmpeg and the other programs** must be installed for all users (`winget install --scope machine ...`, or unzipped somewhere like `C:\Program Files`). Install looks for them on your `PATH`, or where the `--ffmpeg-path` flags say, and records where they are.
- **Environment variables** of your shell do not reach a service: pass flags.
- **Media folders** must be readable by the service's account, and storage locations writable. Most local drives allow reading already.
- **Network shares** need two things. Name them by UNC path (`\\nas\media`), as mapped drive letters do not exist for services. Then, in `services.msc`, change the service's *Log On* account to a user who can open the share, and give that user *Modify* on the data folder and the program folder.
- **The firewall** is opened for the server on private and domain networks. On a network Windows calls public, add a rule yourself.
- **Data you already have** from running `fractal serve` yourself is not moved. Stop it and copy `%LOCALAPPDATA%\fractal` to `%ProgramData%\fractal` before installing.
- **Graphics cards** have not been tried from a service. The `worker started` line in the log lists the video encoders found. If yours is missing, try running the service as your own user.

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
| `FRACTAL_DOWNLOAD_MODELS` | `--download-models` | on | Off never downloads a model for the built-in worker. |
| `FRACTAL_FFMPEG_PATH` | `--ffmpeg-path` | `ffmpeg` | |
| `FRACTAL_FFPROBE_PATH` | `--ffprobe-path` | `ffprobe` | |
| `FRACTAL_FPCALC_PATH` | `--fpcalc-path` | `fpcalc` | |
| `FRACTAL_WHISPER_CLI_PATH` | `--whisper-cli-path` | `whisper-cli` | |
| `FRACTAL_AUTO_UPDATE` | `--auto-update` | on | Off never installs a new version unasked, whatever the settings say. |
| `FRACTAL_UPDATE_URL` | `--update-url` | Fractal's GitHub releases | For a mirror of the releases. |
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
| `FRACTAL_MODELS_DIR` | `--models-dir` | `<work dir>/models` | whisper.cpp models. |
| `FRACTAL_DOWNLOAD_MODELS` | `--download-models` | on | Off never downloads a model. |
| `FRACTAL_NAME` | `--name` | host name | Name of a pool's worker. |
| `FRACTAL_TAKEOVER` | `--takeover` | off | Replace a session the server thinks is alive. |
| `FRACTAL_GPU_DEVICES` | `--gpu-devices` | every GPU (of NVIDIA's, the first) | Which [GPUs](#several-gpus) to use, preferred first. |
| `FRACTAL_AUTO_UPDATE` | `--auto-update` | on | Move to the server's version. |
| `FRACTAL_UPDATE_URL` | `--update-url` | Fractal's GitHub releases | For a mirror of the releases. |

The program paths and log settings are the server's.

## Hardware acceleration

Fractal transcodes in software until told otherwise. Give the server or worker a GPU, then set *Admin > Server Settings > Transcoding > Use of hardware* to **Hardware where there is some**. *Jobs > Capabilities* shows what each worker found, which it works out by encoding and decoding a test picture.

**AMD and Intel (VAAPI, Quick Sync).** Pass the render device to the container, with the group that owns it: uncomment `devices` and `group_add` in [`deploy/compose.yaml`](deploy/compose.yaml), using the number from `stat -c %g /dev/dri/renderD128`. Without Docker, add the server's user to the `render` group and install your GPU's VAAPI driver.

**AMD on Windows (AMF).** Install AMD's driver and use an ffmpeg build with AMF and Direct3D 11 (the "full" builds from gyan.dev have both). Nothing else is needed. Fractal finds each AMD adapter by opening it with ffmpeg and tests each one on its own, so a machine with a Radeon card and the processor's integrated graphics reports both, and the card's AV1 is found although the integrated graphics has none. The worker logs every adapter it finds at start (its number, name and the codecs it encodes), which is how to check what a Windows service sees. Only encoding and decoding are done on the adapter; scaling and tonemapping are done by the processor (or by Vulkan, with *Convert HDR to SDR on the GPU*).

**NVIDIA (NVENC).** Install the driver and the [NVIDIA Container Toolkit](https://docs.nvidia.com/datacenter/cloud-native/container-toolkit/latest/install-guide.html), then give the container the GPU, as the worker in [`deploy/compose.gpu-worker.yaml`](deploy/compose.gpu-worker.yaml) does: the `deploy` section and `NVIDIA_DRIVER_CAPABILITIES`.

### Several GPUs

A worker uses every AMD and Intel GPU it finds on Linux (or every AMD adapter on Windows, see below), and the first NVIDIA one, and shares the tasks it runs at once evenly among them. **It needs to run more than one task at once**: set `--max-tasks` (the built-in worker: *Admin > Server Settings > Workers*) to at least the number of GPUs. Each GPU gets one video rendition at a time before any gets a second.

To choose which are used, or which is preferred, which gets a task when they are equally busy, list them with `--gpu-devices` (the built-in worker: *Admin > Server Settings > Transcoding > GPUs of the built-in worker*), separated by commas. An AMD or Intel GPU is a render node; `ls -l /dev/dri/by-path` shows which is which, and the names there, unlike `renderD128`, do not change between boots:

```
--gpu-devices /dev/dri/by-path/pci-0000:03:00.0-render,/dev/dri/by-path/pci-0000:0a:00.0-render
```

NVIDIA GPUs are numbers, as `nvidia-smi` counts them: `--gpu-devices 0,1`. A bare number is always an NVIDIA GPU.

**On Windows**, an AMD GPU is `amd:` and its adapter number: `--gpu-devices amd:0,amd:1`. The numbers are those of ffmpeg's `-init_hw_device d3d11va=dx:N`, which counts every graphics adapter of the machine, integrated graphics and other makes included, so the AMD ones may be 0 and 1, or 1 and 2. The log of the worker at start lists them, each with its number. Without `--gpu-devices` every AMD adapter is used, the one that encodes the most codecs first, so a discrete card comes before integrated graphics; with it, those named are used in the order given. Only adapters of a kind that the list names are limited by it: `--gpu-devices 1` on a machine with NVIDIA and AMD GPUs chooses NVIDIA GPU 1 and leaves every AMD adapter in use, and `--gpu-devices amd:1,0` chooses AMD adapter 1 and NVIDIA GPU 0.

Transcription and the tonemapping of HDR through Vulkan choose a GPU by themselves. Several GPUs have been tried only in tests, not on real hardware; AMF on Windows has been checked only by hand with ffmpeg, not as a service.

VAAPI has been tested on AMD. NVENC and Quick Sync have not been tried on real hardware yet: if a job fails on them, *Fall back to software* (on by default) keeps work moving, and the task's log says what ffmpeg objected to.

## Workers on other machines

A worker is `fractal worker`, running anywhere that can reach the server over HTTP. It shares no disk with the server: it downloads the source, works on it and uploads the result. It downloads a source once for all the tasks that read it, and the server gives it those tasks first, even ahead of jobs of a higher priority. The source is removed once nothing is reading it and another has to be downloaded, so the work directory needs room for one source for each of `--max-tasks`, and for what is being made. The server runs a worker of its own as well, which *Server Settings > Workers* turns off.

**One machine** (a GPU box, say): *Jobs > Workers > Add worker*, and copy the registration token.

```sh
export FRACTAL_SERVER=http://server-address:8080
export FRACTAL_WORKER_TOKEN=the-token
docker compose -f deploy/compose.gpu-worker.yaml --profile worker up -d --build worker
```

Without Docker: `FRACTAL_TOKEN=the-token fractal worker --server http://server-address:8080`.

**Many alike** (Kubernetes, or a group of containers): *Jobs > Worker Pools > Add pool* gives one enrollment token that they all register with, and they are forgotten when they go. See [`deploy/kubernetes/worker.yaml`](deploy/kubernetes/worker.yaml).

Workers need the same version as the server, and [move to it themselves](#updates) where they can. Over an untrusted network, give them an `https://` address.

## Transcription and whisper models

Fractal can write a transcript of the speech in a title, make subtitles from it, and line up existing subtitles with it. Choose a model under *Server Settings > Transcription* (the default is `base`), then use **Transcribe** on a title's page, or tick it when queueing a transcode. Larger models are more accurate and slower; `large-v3-turbo` (1.6 GB) is a good one if you can wait.

Models are not in the image. The first task that needs one downloads it from [Hugging Face](https://huggingface.co/ggerganov/whisper.cpp), together with a voice activity model, which keeps whisper from inventing lines during silence. Each machine that transcribes keeps its own in its `models` folder. Downloads are checked against checksums built into Fractal.

To work offline, set `FRACTAL_DOWNLOAD_MODELS=false` and put `ggml-{name}.bin` in the models folder yourself, along with [`ggml-silero-v5.1.2.bin`](https://huggingface.co/ggml-org/whisper-vad). The same goes for a model of your own, chosen as *Another model*: Fractal only downloads those that whisper.cpp publishes, and `distil-large-v3`.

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

## Updates

The server looks for a new release when it starts and every six hours, and installs it once nothing is being watched and no scan or other task is running. It then restarts. *Admin > Server Settings > General* shows the version there is, has **Check now** and **Update now**, and turns the automatic installation or the checks off. A remote worker moves to whatever version its server runs, once it has finished the tasks in hand.

A download is only run if its checksums are signed with the key that is built into Fractal.

A program updates itself only if it is a release, is not in a container, and sits in a folder that its user may write to. Otherwise the server tells you, on that page and under the bell, and you update by hand. Letting a service write its own program means that someone who takes over the service can change it for good; keep the folder owned by `root` if you would rather update by hand.

### Docker

The image never replaces its own program. Back up, then:

```sh
git pull
export FRACTAL_VERSION=$(git describe --tags --always)
docker compose -f deploy/compose.yaml up -d --build
```

Upgrade containerised workers at the same time.

### If a new version fails

The database is migrated when the server starts, and there is no way back down. So before it installs a version, the server copies the database to `backups/` in the data directory, keeping the last two, and keeps the old program as `fractal.old` beside the new one. Nothing is rolled back by itself. To return to the old version:

1. Stop the server.
2. Put `fractal.old` back in the place of `fractal`.
3. Delete `fractal.db`, `fractal.db-wal` and `fractal.db-shm` from the data directory, and copy the newest file in `backups/` to `fractal.db`.
4. Set `FRACTAL_AUTO_UPDATE=false`, or the server installs the same version again, and start it.

Upgrading from 0.1.0, which does not update itself, is by hand: replace the program, or pull the new image.

## Development

`make check` runs the linters and tests and builds; `make dev` runs the server with the Angular dev server; `make e2e` runs the end-to-end tests. See [CLAUDE.md](CLAUDE.md) for the layout, [docs/media-server-api-design.md](docs/media-server-api-design.md) for the API, and [docs/load-test.md](docs/load-test.md) for load test results.
