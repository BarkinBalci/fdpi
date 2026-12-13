# Contributing

## Reporting issues

Report bugs and request features with the [issue forms](https://github.com/BarkinBalci/fdpi/issues/new/choose). Report security issues as [SECURITY.md](SECURITY.md) describes, not in an issue.

Issues are public. **Don't include details that could put you at risk**, such as your name, exact location or internet provider, unless you're comfortable with anyone reading them.

## Ground rules

- **Standard library only.** fdpi has no third-party dependencies and no `go.sum`, and CI fails if one appears. This keeps the code anyone runs fully auditable. Discuss in an issue first if you think something needs a dependency.
- **No cgo.** Windows APIs are called through the `syscall` package.
- **Never write visited sites to disk.** Connection details may only be logged with the `-v` flag.

## Local development

You need Go at the version in `go.mod`. Before you push, run the same checks as CI:

```powershell
gofmt -l .
go vet ./...
go test ./...
```

To run fdpi without touching a real installation or your proxy setting:

```powershell
$env:FDPI_HOME = "$PWD\.fdpi-dev"; $env:FDPI_NO_SYSPROXY = "1"; go run ./cmd/fdpi run --open
```

## How the code is organized

| Package | Does |
|---|---|
| `cmd/fdpi` | Command line, and the double-click installer dialogs |
| `internal/proxy` | The proxy, the ClientHello splitting, DNS-over-HTTPS and the site tester. No OS-specific code. |
| `internal/app` | fdpi running in the background: ties the proxy, control page, tray icon and system proxy setting together |
| `internal/ui` | The control page: local web server and its embedded HTML, CSS and JavaScript |
| `internal/tray` | The icon next to the clock |
| `internal/install` | Install, update and uninstall |
| `internal/platform` | Everything OS-specific: proxy setting, start at sign-in, dialogs, registry, single instance |
| `internal/config` | The settings file |
| `internal/icon` | Draws the icon in code |

OS-specific code lives in `_windows.go` files, with `_other.go` stubs. Supporting another OS means adding files next to them.

## Commit messages

Start each commit subject with a [Conventional Commits](https://www.conventionalcommits.org/) prefix. GoReleaser groups the release changelog by it:

| Prefix | Changelog group |
|---|---|
| `feat:` | Features |
| `fix:` | Bug fixes |
| `perf:` | Performance |
| `docs:` | Documentation |
| `test:`, `ci:`, `chore:`, `build:` | left out |
| anything else, such as `refactor:` | Other |

A scope and `!` for breaking changes are fine: `feat(tray)!: drop the double-click action`. Keep the subject short, in the imperative, without a trailing period.

## Releasing

1. Make sure `main` is green.
2. Tag the commit and push the tag:

   ```powershell
   git tag v0.1.0
   git push origin v0.1.0
   ```

   A tag with a suffix, like `v0.1.0-rc1`, becomes a pre-release.
3. `.github/workflows/release.yml` tests, builds with GoReleaser, publishes the release with `checksums.txt`, and adds a build attestation for every file. Releases are immutable: a bad release can't be fixed in place, only replaced by a new version.
