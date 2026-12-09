# Build and Runtime Requirements

NameLens uses pure-Go SQLite (`modernc.org/sqlite`) for local storage and
`sysprims` (Rust FFI via CGO) for daemon process discovery, which requires CGO
and a glibc-based runtime on Linux.

## Requirements

- **CGO required**: `CGO_ENABLED=1` for builds (for `sysprims` FFI).
- **glibc required**: Linux builds must run on glibc-based images/distros.
- **Unsupported**: Alpine/musl.

## Go Build Tags (Important)

NameLens uses `sysprims` via CGO. Builds and tests should use the shared-library
mode for `sysprims`.

- **Use the Make targets**: `make test`, `make check`, `make build` (these set
  the correct tags).
- **If running Go directly**, include: `-tags sysprims_shared`

Examples:

```bash
# Run full test suite
go test -tags sysprims_shared ./...

# Build the CLI
CGO_ENABLED=1 go build -tags sysprims_shared -o bin/namelens ./cmd/namelens
```

If you run `go test` or `go build` without `-tags sysprims_shared`, the build
links the static `sysprims` Rust archive, which can fail on newer Go toolchains
(Go 1.26.11+) due to strict cgo LTO section checks. Always pass
`-tags sysprims_shared` (or use the Makefile targets).

### IDE/Test Runner Note

Some IDEs run `go test` without project-specific tags. Ensure your editor/test
runner includes `sysprims_shared` (or set `GOFLAGS="-tags=sysprims_shared"` in
your shell when debugging locally).

## Recommended Images

- `debian:bookworm-slim`
- `gcr.io/distroless/base-debian12`

## Notes

- Static linking on Linux can be fragile with CGO dependencies. If CI builds
  fail with static link flags, prefer dynamic glibc linking and document the
  requirement.
- macOS builds must run on native runners for CGO (Intel + Apple Silicon).
