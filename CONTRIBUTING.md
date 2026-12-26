# Contributing

## Reporting issues

Report bugs and request features with the [issue forms](https://github.com/BarkinBalci/fdpi/issues/new/choose). Report security issues as [SECURITY.md](SECURITY.md) describes, not in an issue.

Issues are public. **Don't include details that could put you at risk**, such as your name, exact location or internet provider, unless you're comfortable with anyone reading them.

## Ground rules

- **Dependencies:** only well-known, maintained ones, preferably from the Go team (`golang.org/x/...`). Ask in an issue before adding one, especially for networking code.
- **No cgo.** Windows APIs go through `golang.org/x/sys/windows`.
- **Keep no list of visited sites**, in memory or on disk. Site names may only be logged with the `-v` flag.

## Local development

You need Go at the version in `go.mod`. The control page uses [templ](https://templ.guide); after editing a `.templ` file, regenerate:

```powershell
go tool -modfile=tools/go.mod templ generate
```

The exe's icon and manifest are generated from `internal/icon` into `cmd/fdpi/*.syso` with [go-winres](https://github.com/tc-hib/go-winres), a build-time tool only. After changing the icon:

```powershell
go generate ./cmd/fdpi
```

Before you push, run the same checks as CI:

```powershell
gofmt -l .
go vet ./...
go test ./...
go tool -modfile=tools/go.mod govulncheck ./...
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
| `internal/ui` | The control page: local web server, CSS, and a vendored copy of [htmx](https://htmx.org) |
| `internal/ui/views` | The page's templ components |
| `internal/tray` | The icon next to the clock |
| `internal/install` | Install, update and uninstall |
| `internal/platform` | Everything OS-specific: proxy settings, Roblox's links, start at sign-in, dialogs, registry, single instance |
| `internal/config` | The settings file |
| `internal/update` | The daily check for a newer release (tells the user; never downloads) |
| `internal/icon` | Draws the blind-eye icon in code |

OS-specific code lives in `_windows.go` files, with `_other.go` stubs. Supporting another OS means adding files next to them.

## Screenshots

The README's two screenshots are rendered from the real templates and stylesheet, at the window's inner size so they match side by side:

```powershell
$env:FDPI_SCREENS = "$PWD\.screens"; go test ./internal/ui -run TestScreens
$edge = "${env:ProgramFiles(x86)}\Microsoft\Edge\Application\msedge.exe"
& $edge --headless=new --hide-scrollbars --force-device-scale-factor=2 --window-size=480,766 --force-dark-mode --screenshot="$PWD\docs\images\site-test.png" "file:///$PWD/.screens/test.html"
& $edge --headless=new --hide-scrollbars --force-device-scale-factor=2 --window-size=480,766 --blink-settings=preferredColorScheme=1 --screenshot="$PWD\docs\images\window-light.png" "file:///$PWD/.screens/paused.html"
```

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
