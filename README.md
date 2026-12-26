<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/logo-dark.svg">
  <img alt="fdpi" src="docs/images/logo-light.svg" width="200">
</picture>

<p><b>F</b>*** <b>D</b>eep <b>P</b>acket <b>I</b>nspection.</p>

<p>Gets you past censorship that blocks sites by reading their names from your connections.</p>

[![CI](https://github.com/BarkinBalci/fdpi/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/BarkinBalci/fdpi/actions/workflows/ci.yml) [![Release](https://img.shields.io/github/v/release/BarkinBalci/fdpi)](https://github.com/BarkinBalci/fdpi/releases) [![Go version](https://img.shields.io/github/go-mod/go-version/BarkinBalci/fdpi)](go.mod) [![License](https://img.shields.io/github/license/BarkinBalci/fdpi)](LICENSE)

</div>

## Features

- Splits the site name across TLS records and TCP packets, so filters can't read it
- Encrypted DNS, so your provider can't fake answers
- Test a blocked site and switch to the method that gets through
- Site exceptions: give a site its own method, or leave it alone, when it breaks with the method you use everywhere else
- Covers the Roblox app too, including the website's Play button
- Keeps no list of the sites you visit, only the exceptions you add

> [!IMPORTANT]
> fdpi gets you **to** blocked sites. It doesn't make you **anonymous**: your provider still sees which servers you connect to. For that, use [Tor](https://www.torproject.org/) or a VPN you trust.

## Install

1. Download `fdpi_<version>_windows_amd64.exe` (`arm64` for ARM laptops) from [Releases](https://github.com/BarkinBalci/fdpi/releases).
2. [Verify it](#verify-a-download), if you can.
3. Double-click it and choose **Yes**. If SmartScreen warns, choose **More info → Run anyway**: the exe isn't code-signed.

To update, run a newer exe the same way. To remove fdpi, use **Settings → Apps → Installed apps**.

### Verify a download

Releases are built by GitHub Actions from the tagged source, and can't be changed after they're published. With the [GitHub CLI](https://cli.github.com/):

```powershell
gh attestation verify fdpi_0.1.0_windows_amd64.exe --repo BarkinBalci/fdpi
```

## Screenshots

<table>
  <tr>
    <td width="50%" align="center">
      <a href="docs/images/site-test.png"><img alt="A site test: blocked without fdpi, and getting through with TLS records, TCP packets and both" src="docs/images/site-test.png"></a>
      <br>On: site test
    </td>
    <td width="50%" align="center">
      <a href="docs/images/window-light.png"><img alt="fdpi paused, in the light theme, with a Resume button" src="docs/images/window-light.png"></a>
      <br>Paused (light theme)
    </td>
  </tr>
</table>

## Limitations

- Windows only, for now.
- Can't get past blocking by IP address, or filters that reassemble packets before reading them.
- Only covers apps that use the Windows proxy setting or `HTTPS_PROXY`. Browsers and Roblox do; many games don't. An app that reads `HTTPS_PROXY` needs a restart after you turn fdpi on or quit it.
- Doesn't cover UDP, which Roblox and most games use once you're in a game.
- Doesn't cover the Microsoft Store version of Roblox. Use the one from roblox.com.
- Not code-signed, so SmartScreen warns the first time.

## Updates

fdpi checks GitHub for a new release once a day and tells you in its window and tray menu. It never downloads or installs anything itself. Turn the check off in Settings.

## Documentation

- [Contributing](CONTRIBUTING.md): local development, how the code is organised, releasing
- [Security](SECURITY.md): reporting a vulnerability

## License

[MIT](LICENSE)
