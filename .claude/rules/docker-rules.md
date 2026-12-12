# Docker Rules (PART 26)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- NEVER copy or symlink host-built binaries into images.
- ALWAYS keep Dockerfiles and compose files under docker/ and use the documented rootfs overlay.

## CRITICAL - ALWAYS DO
- ALWAYS build from source in Docker with a multi-stage build and CGO_ENABLED=0.
- ALWAYS align image ports, volumes, environment defaults, health checks, labels, and entrypoint with application behavior.
- Pass required OCI metadata as build annotations, not Dockerfile labels; use `/config` and `/data` only inside containers and mount host data explicitly.
- Keep test compose data ephemeral and isolated; use the project test network and named resources.
- Keep disposable containers named and cleaned up specifically: stop each exact container and remove it with `docker rm -v` so anonymous volumes are removed; never use broad host cleanup.

## KEY RULES SUMMARY
- The container may run as root only for the documented low-port exception.

---
For complete details, see AI.md PART 26
