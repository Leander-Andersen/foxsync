# foxsync

Self-hosted, end-to-end encrypted sync of browser profiles to your own Cloudflare Worker, with a profile manager.
Linux-first; Firefox, Waterfox and the Chrome family (Chromium, Chrome, Edge, Brave, Vivaldi, Opera, Opera GX), on Linux
and Windows. On Windows the extensions of the Chrome family are listed only: you install them yourself.

- `worker/`: Cloudflare Worker (API, installer, agent hosting, GUI)
- `agent/`: Go agent (static binary for linux amd64/arm64/armv7)
- `policy/`: what gets synced, and to which layer
- `docs/DESIGN.md`: design

The browser's saved passwords, cookies and sessions are never synced. Password managers, authenticators,
crypto wallets and VPN add-ons are synced without their data, so you sign in to them once on each computer.
Settings an add-on keeps in the browser's own sync storage (`storage.sync`) still sync.

## Install

There is no public foxsync server. You use the server of your company or organisation, or run your own:

- **Somebody runs a server for you:** its administrator gives you the address and an account. The website of that
  server has the download for Windows and Linux and the steps for your computer.
- **You want your own:** see [Deploying](#deploying).

No administrator rights are needed (the Debian package aside), and foxsync keeps itself up to date from signed releases
(`foxsync update`). Trying a test build on Windows: read [docs/before-you-test.md](docs/before-you-test.md) first. The Windows program is not code-signed (see
docs/DESIGN.md section 52).

Useful commands: `foxsync status`, `foxsync profiles`, `foxsync sync`, `foxsync update --check`,
`foxsync doctor`, `foxsync version`.

## Is it syncing correctly?

`foxsync doctor` checks this computer and says, in plain words, what is wrong and what to do about it: the installation,
the server and account, the linked profiles and browsers, the sync state of every part of every profile, and the
conflicts. It changes nothing. Exit status 0: everything is fine, 1: warnings only, 2: something is wrong.
`foxsync doctor --json` prints the same as machine-readable JSON (schema in docs/DESIGN.md section 60);
`--profile <name>` looks at one profile.

For help with a Linux computer where foxsync does not behave, one line also looks at what the program cannot see itself (every
copy of foxsync on PATH, what is running and how it was started, what starts it at login, the installed browsers) and
writes a report file to paste.

The line is your server's `/doctor.sh`. On Windows, run the installed program's own check instead: `%LOCALAPPDATA%\foxsync\foxsync.exe doctor`.

## Diagnostics

If your server has it, foxsync asks once whether it may tell the server's administrator when something fails or is slow, and when both sides changed the same thing (a conflict). Sent: the time, which step, an error code from a fixed list, for a conflict what kind of thing (bookmark, setting, extension and so on), how often or how many, the foxsync version, Windows or Linux with its version and processor type, the browser family, how long it took, rounded numbers of files and bytes, the memory foxsync used, and a random number that only keeps a report from being counted twice. The administrator sees it with the name of the computer and of your account. It never sends error messages, profile or file names, folders, addresses, sites or keys, and sends nothing before you say yes. There are three levels: Off, Errors (what is described above) and Detailed, which for 7 days also records every step of syncing and updating as counts and times (how many bookmarks were found, uploaded and written, what was left out and why), to work out a problem where nothing failed. Only you can switch Detailed on; your administrator can ask. Change the level in Settings or with `foxsync diagnostics off|errors|detailed`; saying no deletes what was sent, and everything is deleted after 14 days anyway. `foxsync diagnostics show` shows exactly what left your computer.

## GUI

- Web app, `/app/` on your server (behind Cloudflare Access): devices, history,
  approvals. It sees metadata only and cannot read your data.
- Local app: run `foxsync ui` on a computer. It opens a page on `127.0.0.1` that can decrypt: it
  shows conflicts with a readable diff for text files, restores versions, opens a profile in Firefox
  or Waterfox, and shares the encryption key with a new device (you type the fingerprint the new
  device printed, so a swapped key is caught).

## Deploying

See [docs/DEPLOY.md](docs/DEPLOY.md) (EU storage, Cloudflare Access, signing key, first release).

The address in `worker/wrangler.toml` is the maintainer's own private server: it is not open to others. To run your own, deploy the Worker to your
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
