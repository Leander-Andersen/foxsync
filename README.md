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

On the website, under Computers: download the file for Windows or for Debian and Ubuntu, open it, then press
**Connect this computer**. The files are offered once the server has a release with installers. The publisher is
unknown to Windows ("Windows protected your PC": **More info**, **Run anyway**).

For many computers there are an MSI (`msiexec /i foxsync-<version>.msi /qn SERVER=https://your.server`) and a .deb;
the commands with your server's address, and their limits, are under Admin, Installers, or
`foxsync admin installers` ([design](docs/design/102-installers.md)).

Or from a terminal:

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
`foxsync doctor`, `foxsync version`.

## Is it syncing correctly?

`foxsync doctor` checks this computer and says, in plain words, what is wrong and what to do about it: the installation,
the server and account, the linked profiles and browsers, the sync state of every part of every profile, and the
conflicts. It changes nothing. Exit status 0: everything is fine, 1: warnings only, 2: something is wrong.
`foxsync doctor --json` prints the same as machine-readable JSON (schema in docs/DESIGN.md section 60);
`--profile <name>` looks at one profile.

For help with a computer where foxsync does not behave, one line also looks at what the program cannot see itself (every
copy of foxsync on PATH, what is running and how it was started, what starts it at login, the installed browsers) and
writes a report file to paste:

```sh
curl -fsSL https://foxsync.isame12.no/doctor.sh | sh
```

```powershell
irm https://foxsync.isame12.no/doctor.ps1 | iex
```

## Diagnostics

If your server has it, foxsync asks once whether it may tell the server's administrator when something fails or is slow, and when both sides changed the same thing (a conflict). Sent: the time, which step, an error code from a fixed list, for a conflict what kind of thing (bookmark, setting, extension and so on), how often or how many, the foxsync version, Windows or Linux with its version and processor type, the browser family, how long it took, rounded numbers of files and bytes, the memory foxsync used, and a random number that only keeps a report from being counted twice. The administrator sees it with the name of the computer and of your account. It never sends error messages, profile or file names, folders, addresses, sites or keys, and sends nothing before you say yes. There are three levels: Off, Errors (what is described above) and Detailed, which for 7 days also records every step of syncing and updating as counts and times (how many bookmarks were found, uploaded and written, what was left out and why), to work out a problem where nothing failed. Only you can switch Detailed on; your administrator can ask. Change the level in Settings or with `foxsync diagnostics off|errors|detailed`; saying no deletes what was sent, and everything is deleted after 14 days anyway. `foxsync diagnostics show` shows exactly what left your computer.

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
