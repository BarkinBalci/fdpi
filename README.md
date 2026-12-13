# fdpi

fdpi gets around internet blocking that works by reading the site name from your connections. Many censorship systems (deep packet inspection, "DPI") read the site name your browser sends when it opens an HTTPS connection, and block it. fdpi splits that first message so the name never appears in one piece. The site still receives it normally.

- **Windows 10 and 11**, x64 and ARM. No admin rights needed.
- **Built from source you can read:** Go's standard library only, with no third-party code, no cgo, no drivers and no bundled binaries.
- **Runs quietly in the background,** with an icon next to the clock and a small control window.

> [!IMPORTANT]
> fdpi helps you **reach** blocked sites. It does **not** make you anonymous. Your internet provider can still see which servers you connect to, when, and how much data you send. If you need to hide what you do online, use [Tor Browser](https://www.torproject.org/) or a trustworthy VPN instead of, or as well as, fdpi.

## Install

1. Download `fdpi_<version>_windows_amd64.exe` from [Releases](https://github.com/BarkinBalci/fdpi/releases). For ARM laptops (e.g. Snapdragon), use `windows_arm64`.
2. Optional, but recommended: [verify the download](#verify-your-download).
3. Double-click it. Windows SmartScreen may warn that the publisher is unknown, because the file isn't code-signed. Choose **More info → Run anyway**.
4. Choose **Yes** to install.

fdpi installs itself for your user only, in `%LOCALAPPDATA%\fdpi`, and then:

- starts now and every time you sign in;
- sets Windows to send browser traffic through it (on this computer only);
- adds itself to the Start menu and to **Settings → Apps → Installed apps**.

## Use

fdpi's icon sits next to the clock (you may need to click the **^** arrow). It's blue while fdpi is active and grey while paused.

- **Click** the icon to open fdpi's window.
- **Right-click** it to pause, resume, open the log or quit.

In the window you can:

- **Test a site.** Enter a site that's blocked for you, and fdpi tries every method and tells you which one gets through. Click **Use** to switch to it.
- **Change settings:** the method, the delay between split packets, and the DNS server.
- **See recent connections.** These are kept in memory only and are gone when fdpi stops.

**Pause** turns fdpi off without uninstalling it: Windows goes back to connecting directly. **Quit** stops fdpi until you next sign in or start it from the Start menu.

## Uninstall

Use **Settings → Apps → Installed apps → fdpi → Uninstall**, or the **Uninstall** button in fdpi's window. Either one stops fdpi, switches the Windows proxy setting back off, and deletes fdpi's files and settings.

If fdpi was stopped some other way (for example in Task Manager) and web pages won't load, turn the proxy off in **Settings → Network & internet → Proxy**, or start fdpi again.

## Verify your download

Every release is built by GitHub Actions from the tagged source, never on someone's computer, and comes with a signed build attestation. To check that a file came from this repository's release workflow, install the [GitHub CLI](https://cli.github.com/) and run:

```powershell
gh attestation verify fdpi_0.1.0_windows_amd64.exe --repo BarkinBalci/fdpi
```

Releases are [immutable](https://docs.github.com/en/code-security/supply-chain-security/understanding-your-software-supply-chain/immutable-releases): once published, their files can't be replaced. `checksums.txt` in each release lists every file's SHA-256, which you can compare with `Get-FileHash <file>`.

## What fdpi stores

| Where | What |
|---|---|
| `%LOCALAPPDATA%\fdpi\config.json` | Your settings, and a random key that lets only fdpi's own window control it |
| `%LOCALAPPDATA%\fdpi\fdpi.log` | Start, stop, setting changes and errors. **No site names.** Restarted when it reaches 1 MB. |
| Memory only | The recent-connections list |

fdpi sends nothing anywhere except your own connections and DNS lookups, to the encrypted DNS server you choose (Cloudflare `1.1.1.1` by default).

## How it works

fdpi runs a proxy on `127.0.0.1:8881` and points the Windows proxy setting at it.

1. **HTTPS:** when your browser opens a connection, its first message (the TLS ClientHello) contains the site name in plain text. fdpi cuts that message through the middle of the name, in one or both of these ways:
   - **TLS records:** sends it as two TLS records. Servers must accept this by the TLS standard, but many DPI systems only look at the first record.
   - **TCP packets:** sends it as several small TCP packets with a short pause between them.

   Your browser's encryption is never touched: fdpi only changes how the bytes are cut, so certificates stay valid and fdpi can't read your traffic.
2. **HTTP:** the `Host:` header is split across packets the same way.
3. **DNS:** lookups go over DNS-over-HTTPS, so your provider can't fake DNS answers to block sites.

The control window is a small local web page on `127.0.0.1:8882`, opened as an app window. Only fdpi's own window can use it:
- requests must be addressed to exactly that address;
- each window is unlocked by a one-time link;
- every change needs a header other websites can't send.

### What it can't do

- Get past blocking **by IP address**.
- Get past DPI systems that **reassemble** split messages before reading them.
- Help apps that **ignore the Windows proxy setting**, such as many games.
- Help with HTTP/3 (QUIC): browsers don't use QUIC through a proxy, so they fall back to regular HTTPS.

## Command line

The release exe is a windowed program, but it accepts commands when started from a terminal:

```text
fdpi install              install for this user and start it
fdpi uninstall [--quiet]  remove it from this computer
fdpi run [--open] [-v]    run in the background with a tray icon
fdpi proxy [flags]        run just the proxy in this terminal (see fdpi proxy -h)
fdpi version              print the version
```

## Build from source

You need Go at the version in `go.mod`. Nothing else.

```powershell
go test ./...
$env:CGO_ENABLED = "0"; go build -trimpath -ldflags "-s -w -H=windowsgui" -o fdpi.exe ./cmd/fdpi
```

For development, `FDPI_HOME` keeps fdpi's files in another folder, and `FDPI_NO_SYSPROXY=1` stops `fdpi run` from changing the Windows proxy setting:

```powershell
$env:FDPI_HOME = "$PWD\.fdpi-dev"; $env:FDPI_NO_SYSPROXY = "1"; go run ./cmd/fdpi run --open
```

See [CONTRIBUTING.md](CONTRIBUTING.md) for how the code is organized, and [SECURITY.md](SECURITY.md) to report a vulnerability.

## License

[MIT](LICENSE)
