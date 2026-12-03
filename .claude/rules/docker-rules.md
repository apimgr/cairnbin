# Docker Rules Rules (PART 26)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- NEVER copy or symlink host-built binaries into images.
- ALWAYS build from source in Docker with a multi-stage build and CGO_ENABLED=0.
- ALWAYS keep Dockerfiles and compose files under docker/ and use the documented rootfs overlay.

## CRITICAL - ALWAYS DO
- ALWAYS align image ports, volumes, environment defaults, health checks, labels, and entrypoint with application behavior.
- Keep test compose data ephemeral and isolated; use the project test network and named resources.
- Keep disposable containers named and cleaned up specifically; never use broad host cleanup.

## KEY DECISIONS (pre-answered)
| Question | Answer | Spec Reference |
|----------|--------|----------------|
| Build | Build inside the Go toolchain image; no checked-in binary artifacts. | PART 26 |
| Runtime | Use docker/rootfs for runtime overlay files. | PART 26 |

## QUICK REFERENCE
- The container may run as root only for the documented low-port exception.

---
For complete details, see AI.md PART 26
