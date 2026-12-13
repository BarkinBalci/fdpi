# fdpi

**F**\*\*\* **D**eep **P**acket **I**nspection. Yes, really. 🖕

fdpi gets you past censorship that blocks sites by reading their name from your connection. It splits that name across packets so the filter can't read it, while the site still gets it fine.

> [!IMPORTANT]
> fdpi gets you **to** blocked sites. It doesn't make you **anonymous**: your provider still sees which servers you connect to. For that, use [Tor](https://www.torproject.org/) or a VPN you trust.

## Install

1. Download `fdpi_<version>_windows_amd64.exe` (or `arm64`) from [Releases](https://github.com/BarkinBalci/fdpi/releases).
2. Double-click it. If SmartScreen warns, choose **More info → Run anyway** (the exe isn't code-signed).

No admin rights needed. fdpi starts at sign-in and lives next to the clock. Uninstall it from **Settings → Apps**.

## Verify a download

Releases are built by GitHub Actions from the tagged source and can't be changed after publishing.

```powershell
gh attestation verify fdpi_0.1.0_windows_amd64.exe --repo BarkinBalci/fdpi
```

## How it works

fdpi is a local proxy that Windows sends browser traffic through. It splits the TLS ClientHello (and the HTTP `Host` header) across TLS records and TCP packets, and resolves names over DNS-over-HTTPS. Your encryption is never touched.

It can't help when a site is blocked by IP address, or when the filter reassembles packets before reading them.

Visited sites are never written to disk.

## Build

```powershell
go test ./...
go build -trimpath -ldflags "-H=windowsgui" -o fdpi.exe ./cmd/fdpi
```

See [CONTRIBUTING.md](CONTRIBUTING.md) for development and [SECURITY.md](SECURITY.md) to report a vulnerability.

## License

[MIT](LICENSE)
