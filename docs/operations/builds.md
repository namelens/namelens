# Build and Runtime Requirements

NameLens uses pure-Go SQLite (`modernc.org/sqlite`) for local storage and
`sysprims` (Rust FFI via CGO) for daemon process discovery, which requires CGO
and a glibc-based runtime on Linux.

## Requirements

- **CGO required**: `CGO_ENABLED=1` for builds (for `sysprims` FFI).
- **glibc required**: Linux builds must run on glibc-based images/distros.
- **Unsupported**: Alpine/musl.

## Go Build Notes

NameLens uses `sysprims` and `docprims` via CGO, linking their bundled static
FFI archives by default so release binaries are standalone (no external
`libsysprims_ffi` shared library required at runtime).

- **Use the Make targets**: `make test`, `make check`, `make build`.
- **If running Go directly**, ensure `CGO_ENABLED=1` is set:

```bash
# Run full test suite
go test ./...

# Build the CLI
CGO_ENABLED=1 go build -o bin/namelens ./cmd/namelens
```

## Recommended Images

- `debian:bookworm-slim`
- `gcr.io/distroless/base-debian12`

## Notes

- Static linking on Linux can be fragile with CGO dependencies. If CI builds
  fail with static link flags, prefer dynamic glibc linking and document the
  requirement.
- macOS builds must run on native runners for CGO (Intel + Apple Silicon).
