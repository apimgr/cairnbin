# Installation

The commands below are for an operator installing Cairnbin on the intended
machine. Run the system installation and service-management commands on the
target machine yourself — not by AI. Automated tests use disposable containers
or virtual machines.

## Docker (recommended)

```bash
docker run -d \
  --name cairnbin \
  -p 172.17.0.1:64580:80 \
  -p 9999:9999 \
  -v cairnbin-config:/config \
  -v cairnbin-data:/data \
  ghcr.io/apimgr/cairnbin:latest
```

## Binary

Download the latest binary for your platform from [GitHub Releases](https://github.com/apimgr/cairnbin/releases).

```bash
# Linux amd64
curl -q -LSsf -Lo cairnbin https://github.com/apimgr/cairnbin/releases/latest/download/cairnbin-linux-amd64
chmod +x cairnbin
./cairnbin
```

Available platforms: `linux-amd64`, `linux-arm64`, `darwin-amd64`, `darwin-arm64`,
`windows-amd64.exe`, `windows-arm64.exe`, `freebsd-amd64`, `freebsd-arm64`.

The installer downloads the release for the current OS and architecture,
places it in `INSTALL_DIR` (default `/usr/local/bin`), and prints its version.
Review the [installer script](https://github.com/apimgr/cairnbin/raw/main/scripts/install.sh)
before running it. For an automated Linux/macOS install:

```bash
curl -q -LSsf https://github.com/apimgr/cairnbin/raw/main/scripts/install.sh | bash
```

Set `INSTALL_DIR` to choose the destination directory (default: `/usr/local/bin`).
Set `VERSION` to install a specific release tag; otherwise the latest release is used.

## Docker Compose

Copy `docker/docker-compose.yml` into a deployment directory of your choice (never run it from a source checkout) and start it there; `./volumes/config` and `./volumes/data` are created next to the file.

```bash
mkdir -p /srv/cairnbin && cp docker/docker-compose.yml /srv/cairnbin/
cd /srv/cairnbin && docker compose up -d
```

The defaults work without an `.env` file. To customize deployment values, set
`IMAGE_TAG`, `HOST_BIND`, `HTTP_PORT`, `TERMBIN_PORT`, `CONFIG_PATH`, or
`DATA_PATH` in the shell or in an operator-managed `.env` file.

## Systemd Service

```bash
sudo ./cairnbin --service --install
sudo systemctl start cairnbin
sudo systemctl enable cairnbin
```

`--service --install` creates the `cairnbin` service account and its directories before installing, enabling, and starting the service. On startup the binary binds its port and drops privileges to that account. Other init systems (OpenRC, SysVinit, runit, rc.d, launchd and Windows services) use the same command.
Generated systemd and OpenRC definitions set the service process `HOME` to the resolved data directory, which is owned by the service account and remains the process home after privilege drop.

## Build from Source

Requires Docker only — no local Go installation needed.

```bash
git clone https://github.com/apimgr/cairnbin
cd cairnbin
make build        # debug binaries → $PROJECT_TMP_DIR/go/bin/
make release      # production binaries and checksums → $PROJECT_TMP_DIR/go/release/
```

Both targets run the Go toolchain inside Docker; no local Go installation is
needed. Set `PROJECT_TMP_DIR` to choose the task-scoped output directory.

## First Run

The server works with zero configuration. On first run it creates:

- Config: `/etc/apimgr/cairnbin/server.yml` (Linux)
- Data / DB: `/var/lib/apimgr/cairnbin/db/server.db` (Linux)
- Logs: `/var/log/apimgr/cairnbin/` (Linux)

On first run the server binds all interfaces on a random port in the 64000-64999 range and saves it to `server.yml`; the chosen URL is printed to the console at startup. Pass `--port` to pin a specific port.
