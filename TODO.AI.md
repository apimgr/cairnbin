# TODO

## Go project conventions

- Add the required `dev` and `local` Makefile targets.
- Add `-trimpath` to release linker flags and `-s -w` to debug linker flags.
- Set `GO_CACHE` and `GO_BUILD` to the project-scoped defaults from the Go conventions.
- Declare `BuildDate` in `src/version.go` and wire it to the build date linker flag.
