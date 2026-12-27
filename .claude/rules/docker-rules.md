# Docker Rules (PART 26)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- NEVER copy or symlink host-built binaries into images.
- ALWAYS keep Dockerfiles and compose files under docker/ and use the documented rootfs overlay.

## CRITICAL - ALWAYS DO
- ALWAYS build from source in Docker with a multi-stage build and CGO_ENABLED=0.
- ALWAYS align image ports, volumes, environment defaults, health checks, labels, and entrypoint with application behavior.
- Apply OCI metadata as build annotations, including the resolved binary license and documentation URL; do not use Dockerfile `LABEL` blocks for these values.
- Every shipped image's final stage includes `bash`, `curl`, `tor`, `i2pd`, `tini`, `tzdata`, and `ca-certificates`; image checks verify the commands and overlay health.
- Pass required OCI metadata as build annotations, not Dockerfile labels; use `/config` and `/data` only inside containers and mount host data explicitly.
- Keep test compose data ephemeral and isolated; use the project test network and named resources.
- Production and development Compose use the fixed project service container names; tests use a per-run `{project_name}-XXXXXXXX` name so concurrent runs do not collide.
- Keep disposable containers named and cleaned up specifically: stop each exact container and remove it with `docker rm -v` so anonymous volumes are removed; never use broad host cleanup.
- Remove only local images built by this project when no longer needed; never remove pulled base, database or browser images.
- Third-party registry publishing is optional and uses the documented `DOCKER_USERNAME`, `DOCKER_TOKEN`, `DOCKER_REGISTRY`, and `DOCKER_ORG` settings; the primary provider registry remains the release source.

## KEY RULES SUMMARY
- The container may run as root only for the documented low-port exception.

---
For complete details, see AI.md PART 26
