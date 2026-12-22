# foxsync

Self-hosted, end-to-end encrypted sync of full Firefox and Waterfox profiles to your own
Cloudflare Worker, with a profile manager. Linux-first.

- `worker/`: Cloudflare Worker (API, installer, agent hosting, GUI)
- `agent/`: Go agent (static binary for linux amd64/arm64/armv7)
- `policy/`: what gets synced, and to which layer
- `docs/DESIGN.md`: design

The browser's saved passwords, cookies and sessions are never synced. Password managers, authenticators,
crypto wallets and VPN add-ons are synced without their data, so you sign in to them once on each computer.
Settings an add-on keeps in the browser's own sync storage (`storage.sync`) still sync.

## Install

```sh
curl -fsSL https://foxsync.isame12.no/install.sh | sh
```

POSIX sh, no root. It downloads the static agent to `~/.local/bin/foxsync`, verifies the sha256 and
(with `openssl` 3) the ed25519 release signature, then runs `foxsync enroll`. Enroll prints a code
and a key fingerprint; approve the code in the web app. The agent then runs as a systemd user
service (or cron / autostart) and keeps itself up to date from signed releases (`foxsync update`).

On Windows (64-bit), in PowerShell, per user and without administrator rights:

```powershell
irm https://foxsync.isame12.no/install.ps1 | iex
```

It verifies the same signed manifest, installs to `%LOCALAPPDATA%\foxsync`, registers a Task Scheduler task that starts
the agent at logon and opens the GUI. The program is not code-signed (see docs/DESIGN.md section 52).

Useful commands: `foxsync status`, `foxsync profiles`, `foxsync sync`, `foxsync update --check`,
`foxsync version`.

## GUI

- Web app, `https://foxsync.isame12.no/app/` (behind Cloudflare Access): devices, history,
  approvals. It sees metadata only and cannot read your data.
- Local app: run `foxsync ui` on a computer. It opens a page on `127.0.0.1` that can decrypt: it
  shows conflicts with a readable diff for text files, restores versions, opens a profile in Firefox
  or Waterfox, and shares the encryption key with a new device (you type the fingerprint the new
  device printed, so a swapped key is caught).

## Deploying

See [docs/DEPLOY.md](docs/DEPLOY.md) (EU storage, Cloudflare Access, signing key, first release).

`foxsync.isame12.no` in this repository is the maintainer's own server. To run your own, deploy the Worker to your
domain and generate your own release signing key (`agent/scripts/gen-signing-key.sh`): the committed
`agent/internal/release/pubkey.pem` is the maintainer's public key, so agents built from this repository only accept
updates signed by the maintainer until you replace it with yours and build your own release.

## License

foxsync is source available, not open source. It is licensed under the
[PolyForm Noncommercial License 1.0.0](LICENSE): you may use, change and share it for any noncommercial purpose, and
every copy you pass on must include the license and the `Required Notice:` lines in [NOTICE](NOTICE). Commercial use
needs a separate license from the copyright holder, Leander Thormodsrud Andersen: write to
[support@andersen-it.no](mailto:support@andersen-it.no). This summary is not the license; the text in
[LICENSE](LICENSE) is what applies.

Versions up to and including v0.11.0-b.5 were published under the Apache License 2.0 and stay available under it.
Bundled third-party components keep their own licenses, see [NOTICE](NOTICE).

## Contributing

Bug reports and suggestions are welcome as GitHub issues. Code contributions (pull requests) are not accepted for now.
