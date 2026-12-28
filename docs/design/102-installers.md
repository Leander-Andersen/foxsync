## 102. Installers

Status: **built**: the program's part, the MSI and .deb, the download routes, the release step and the pages. What was
tried is marked "tried"; the MSI has not been installed anywhere yet.

On a rented Windows Server computer (2026-12-27, `check-windows.py --setup`, files built for the run and signed with a
throwaway key): Microsoft Defender found nothing in `setup --yes` from the file under its setup name, marked as downloaded,
nor in the five minutes after it, the repair and the uninstall. That says nothing about released files, which the same
check takes with `--setup <folder>`, and nothing about SmartScreen.

Built differently from the text below:

- The website asks `info.json?page`, which answers 200 with no files where `info.json` says 404 or 503.
- On a starter without an own copy the page (102.5) also installs: `POST /local-api/connect-to/install`, then the person's
  own foxsync serves a new page in a new tab.
- The walkthrough and the link's page grey out an administrator's address ("Set by your administrator"). The link's
  page says that a website asks, stresses the domain and warns of another alphabet. The walkthrough names the
  server on every step until the computer is set up.

Until 0.12 foxsync is installed with a command in a terminal (`install.sh`, `install.ps1`). Now there are files to open
and packages to roll out. There are many servers, and all serve the same signed files, so no file can contain an address.

### 102.1 The one idea

**Every installer is only a starter.** The foxsync that works for a person always lives in that person's own folder
(`%LOCALAPPDATA%\foxsync`, `~/.local/bin`), as today, and is put there by one piece of code (`internal/setup`) from the
signed manifest of the server. So update, roll back, `foxsync.pair`, scheduled task, doctor and uninstall stay as they are,
and no package manager ever owns a file that the updater replaces.

| For | File | What it is |
|---|---|---|
| one person, Windows | `foxsync-setup-<host>.exe` | the release's `foxsyncw-windows-amd64.exe`, byte for byte, under another name |
| companies, Windows | `foxsync-<version>.msi` | for the whole computer: the same program in Program Files as a starter, Start menu, link, server address |
| Debian, Ubuntu | `foxsync_<version>_<arch>.deb` | the same for Linux: starter in `/usr/lib/foxsync`, menu entry, link |
| terminals | `install.sh`, `install.ps1` | stay |

Where the address comes from, first match wins:

1. a computer that is connected: its own. Nothing below changes it, ever (only the steps of section 91 do);
2. policy: `HKLM\Software\Policies\foxsync`, then `HKCU\Software\Policies\foxsync`, value `ServerUrl` (REG_SZ);
   Linux: `/etc/foxsync/server`, one line, made by the administrator (the package does not contain it);
3. what the MSI was given: `HKLM\Software\foxsync`, `ServerUrl`;
4. a confirmed `foxsync://` link;
5. the installer's file name;
6. typing it.

2 and 3 are an administrator's: they always win, the person cannot type another one, and a link to another server is
refused with both addresses shown. All go through `api.ParseServer` and have one spelling (`setup.Origin`: small letters,
no final dot, no default port), so the same server never counts as two. Only where it is true does foxsync say that an
administrator gave an address; otherwise it says where it comes from. An unusable value counts as none, and doctor says so.

### 102.2 Windows, one person

**foxsyncw.exe itself is the installer.** It already has the release key, the download with its checks and the floor. A
separate small program would be one more unsigned file that nobody knows, and the check of the manifest twice.
An MSI does not suit one person: it cannot read its own name without a custom action and wants to own its files.
The price: Defender's verdict sticks to a file (section 81), so a verdict on the installer also hits the update. The gate in
102.8 is therefore for both at once.

**When it is setup.** The program was started without arguments and is not in an installed place: its name starts with
`foxsync-setup`, or there is no `foxsync.exe` beside it. Without arguments in an installed place it opens the page (today:
nothing visible). This is decided before `state.Open`, so that looking at the window and cancelling leaves nothing behind.

**The name.** `foxsync-setup-<host>[_<port>].exe`; `:` is not allowed in file names, and `_` never occurs in our hosts.
Read case-insensitively, up to the first character outside `a-z 0-9 . - _`, without `.exe`. So these all work:
`...example.org (1).exe`, `...example.org(1).exe`, `...example.org - Copy.exe`. The host needs a dot and a last label of
letters (or `xn--`), so `example.org-1` is refused rather than guessed. Anything else means: no address, the field is empty.
The name is a suggestion that the person confirms, never proof: anybody can rename a file.

**The window** (native, no browser needed yet): "Install foxsync", the address, a note that says where it comes from,
Install and Cancel, then a progress line. An address that nobody can change (administrator, link, connected computer) is
text, broken into lines so that none of it is cut off; where nobody vouches for it (link, file name) the end of the host,
which says whose it is, stands large below (`setup.Domain`: two labels, three for endings like `co.uk` and services that
give names away; there is no full list of public endings), and `xn--` is pointed out. **After a link** the heading is
"A website asks to connect this computer" and **Cancel is the default button**: Enter pressed for the browser's own
question must not install. `DialogBoxIndirectParamW` through
`golang.org/x/sys/windows`, no new dependency. After Install:

1. fetch the manifest from that server, check signature and floor, download **both** programs, check size, sha256 and `MZ`
   (`release.InstallInto`, the same code as an update). The starter does not copy itself: one way for all starters, and
   the installed version is the one the server wants, however old the downloaded file is;
2. PATH, Start menu link, then the *installed* `foxsync.exe install-service` and `install-desktop`, as `install.ps1` does;
3. start the tray, open `gui --ask <host>`: the page shows the address once more and saves and contacts nothing before
   Connect, so a server that approves a computer by itself leads nowhere without the person's yes. (An installed foxsync
   older than 0.13 has no such question: it is opened without an address. In a terminal the person typed it, and `gui
   --server` as before.) The approval, the key and the profiles are the existing pages. Started as administrator, setup
   opens nothing, since everything it started would have those rights; it asks to start foxsync from the Start menu.

| Found on the computer | What the window offers |
|---|---|
| nothing | Install |
| foxsync, not connected | Install; the confirmed address replaces the saved one (section 91) |
| connected to the same server | "foxsync is installed." Open, or Repair |
| connected to another server | "This computer is connected to A, not B. Nothing was changed." Open; Settings, Change address is where to do it |

Repair is step 1 and 2 again; settings, keys and links stay, and what the person switched off (`uninstall-service`,
`uninstall-desktop`) stays off. Setup never installs an older version than the one there: a program that does not say its
version within 30 s is not replaced, and `foxsync.pair` counts too. A server's version older than the setup program itself
is named first and needs a second press (terminal: a yes, or `--yes`). Two setups or updates take turns
(`platform.LockDir`), and downloads left by a killed one are removed after a day. Running
programs are handled as in an update (rename, restart). A second start while a window is open brings that window to the front.

**No administrator rights.** Windows' guess that a program called "setup" needs them applies only to 32-bit programs without
an execution level ([UAC architecture](https://learn.microsoft.com/windows/security/application-security/application-control/user-account-control/architecture#installer-detection-technology));
ours is 64-bit. Both programs get a manifest all the same (`asInvoker`, common controls 6, DPI), as Microsoft recommends.
Started as administrator, setup says that it installs for this account and that this is not needed.

**SmartScreen.** A browser marks the download, and an unsigned file starts with no reputation *in every version*
([SmartScreen reputation](https://learn.microsoft.com/windows/apps/package-and-deploy/smartscreen-reputation)). So people
will see "Windows protected your PC" and need More info, Run anyway. The download page says so beforehand, in plain words,
with the way to check the file. Where Smart App Control is on, unknown unsigned programs do not start at all and there is
no "anyway" ([overview](https://learn.microsoft.com/windows/apps/develop/smart-app-control/overview)); it is off on
computers managed by a company. The page says that too. We do nothing to the mark: no removing, no archive around the file, no
advice to switch protection off. The programs setup downloads carry no mark, like those of every update today.

**Planted DLLs.** A program in Downloads looks for DLLs beside itself. Ours are loaded by `NewLazySystemDLL`, also in
the tray library (looked up), and a test keeps `NewLazyDLL` and `LoadLibrary` out. For the DLLs that Windows' own
libraries load, the first thing in `main` is `SetDefaultDllDirectories(LOAD_LIBRARY_SEARCH_SYSTEM32)`. It covers loads by
name and their dependencies ([SetDefaultDllDirectories](https://learn.microsoft.com/windows/win32/api/libloaderapi/nf-libloaderapi-setdefaultdlldirectories)).
It does **not** cover the import table, which is loaded before `main` (ours names only `kernel32.dll`, a
[known DLL](https://learn.microsoft.com/windows/win32/dlls/dynamic-link-library-search-order); a test holds that), nor a
load with its own search flags or a full path. `check-windows.py --setup` puts copies of Windows' DLLs beside the setup
file and reads which modules the window loaded (`scripts/windows/dllprobe.py`).

**One menu entry.** Where a foxsync for the whole computer has its entry (the MSI's Start menu shortcut, the `.deb`'s
application-menu entry, each with its program and marker), a person's own foxsync (0.13 or newer) takes its own entry
away, after noting that in its data folder; it puts it back once the computer's one is gone. It looks when the
background sync starts, at the tray's and the page server's repairs, after an update, in a repair by setup and in
`foxsync doctor`. Without the note no entry is removed; on Linux only an unchanged one. A starter that hands over to
an own foxsync older than 0.13 without a command passes `gui`, as 0.12 then only prints its help.

### 102.3 Windows, companies

**An MSI for the whole computer, not per user.** Intune takes both, but a per-user MSI would own files the updater
replaces, and one computer with several people would need it several times. A dual package adds a mode nobody asked for.

It contains: `foxsyncw.exe` and the marker `foxsync.system` in `C:\Program Files\foxsync`, a Start menu entry for everybody,
the `foxsync://` handler in `HKLM\Software\Classes`, and `ServerUrl`. **No code of ours runs while it installs**: no custom
action program, no service, no task, no Run key. It needs no restart.

    msiexec /i foxsync-0.13.0.msi /qn SERVER=https://foxsync.example.org
    msiexec /x foxsync-0.13.0.msi /qn

- **First use.** A person opens foxsync in the Start menu or presses "Connect this computer" in the web app. The starter sees
  the marker beside it. Has this person a foxsync in their own folder? Then it starts that one with the same arguments
  (**handover**; on Linux it becomes that program, so signals reach it) and ends. **A starter that did not hand over, for
  whatever reason (no copy, one that cannot be used or does not start, root), does only what installs or repairs**: its
  page changes nothing else, and with a broken copy it offers the repair and says why. A link is answered by the starter
  itself while the own copy is older than 0.13. If there is no copy, the window of 102.2 opens with the address filled in. Nothing starts at sign-in for people
  who never opened foxsync: they must sign in, be approved and get the key themselves anyway, and a program that installs
  itself at every sign-in is what antivirus programs look for. The link belongs in the company's own message or the invitation.
- **Several people**: each has an own copy, an own task (`foxsync-<SID>`), own keys. About 40 MB each, twice that after an update (`.prev`).
- **Updates** happen in the person's folder, as the server says; Program Files is never written. The starter gets old and that
  is fine, because it installs what the server wants. A new MSI is needed only when a release says so (release key or
  `internal/setup` changed).
- **Intune**: line-of-business app, device context, command-line arguments `SERVER=https://...` (only one is possible, one is
  enough), and *Ignore app version* = Yes, which Microsoft means for apps that update themselves
  ([add a LOB app](https://learn.microsoft.com/intune/app-management/deployment/add-lob-windows)). As a Win32 app: detection
  by MSI product code without version check, or the file `C:\Program Files\foxsync\foxsyncw.exe`; not the file's version.
- **Group Policy**: software installation has no field for properties; set the address with the policy value instead.
  Policy belongs under `Software\Policies` and beats a preference
  ([registry-based policy](https://learn.microsoft.com/previous-versions/windows/desktop/policy/implementing-registry-based-policy)).
- **Uninstall** removes the starter for everybody. The copies in people's folders stay and go on: Windows Installer cannot clean
  other people's folders without a program running as SYSTEM in them, which we do not want. For a full removal: revoke the
  computers (section 99), and run `"%LOCALAPPDATA%\foxsync\foxsync.exe" uninstall --yes` as the person. The page for
  administrators says this next to the uninstall command, not in small print.
- Two entries under Apps are normal: "foxsync" (this person) and "foxsync (starter for all users)".

**AppLocker's default rules** let ordinary people run programs only from Windows and Program Files
([executable rules](https://learn.microsoft.com/windows/security/application-security/application-control/app-control-for-business/applocker/executable-rules-in-applocker)).
There the person's copy is blocked. Without code signing no publisher rule is possible, and a hash rule is needed for every
version. Setup must recognise the refusal and say "Your organisation does not allow programs in your own folder". The real
answer is code signing, or a mode that runs from Program Files and leaves updates to the administrator; neither is in 0.13.

**The window** (a double click; `/qn` and `/qb` show none of it). Our own few dialogs, since `wixl`'s stock ones are built
around pictures: the server's address (a field, or read-only when `SERVER`, the address saved by an earlier installation or a
policy gives it) and Install; progress; a last page with "Open foxsync" ticked. Opened again when installed: Repair, Remove
(which says that each person's own foxsync stays), Cancel. The last page is the only place a program is started from, by two
actions that are in no sequence: the installed starter, run by the window's process and so as the person, never by the elevated
installer. After Repair it is `foxsyncw.exe repair`.

**The person's own copy** is looked after by the starter, in its setup window, only for the account that runs it: after Repair,
and from the Start menu when a part of the copy is missing, does not run or is of another version, it runs the same
`health.Repair` as `foxsync repair` (signed release of the copy's version, autostart, menu entries, background sync) and says
how it went. A copy older than the starter runs its own `foxsync update` at once (the server's target and the signature rules as
ever), once per version of the starter.

**Tool: `wixl`** (package `wixl`, from msitools, LGPL-2.1+, in Debian 13). It is only used to build, nothing of it is in the MSI.
WiX itself needs Windows or .NET. It drops things without a word, so `packaging/windows/finish-msi.py` finishes the file with
`msibuild` and `agent/scripts/check-installers.py` reads it back (tried with 0.106):

- `Secure="yes"` on a property is ignored. `SERVER` is put into `SecureCustomProperties`, or it is lost when an ordinary
  person installs with an administrator's password. The build fails when it is missing;
- `Schedule` on the major upgrade is ignored, so the old version would be removed *before* the new files are copied, after
  Windows has already decided which to copy. It is moved after `InstallFinalize`, and the File table gets a version for the
  program (`x.y.z.N`, the release `x.y.z.65535`); without one an unversioned new file never replaces the installed one;
- `ServerUrl` survives an upgrade without `SERVER=`: `AppSearch` reads it into `SAVEDSERVER`, a type 51 action copies it when
  `SERVER` is empty (the effect is to be seen on Windows);
- the same input gives the same MSI: the times in the cabinet come from the files, those of the summary are written over, and
  the package code is made from the content. Time: `SOURCE_DATE_EPOCH`, else the last commit's.

**Versions.** Windows Installer compares only the first three numbers, at most 255.255.65535
([ProductVersion](https://learn.microsoft.com/windows/win32/msi/productversion)). `x.y.z-b.N` therefore becomes `x.y.z`, with
`AllowSameVersionUpgrades`, so that b.2 replaces b.1 and the release replaces both. That alone would also let b.1 replace the
release, so each MSI writes the value `Build-x.y.z` (N, the release 65535), searches for it, and has the launch condition
`Installed OR NOT SAVEDBUILD OR SAVEDBUILD <= <its own>`. A higher `x.y.z` is refused by the major upgrade itself. Release
versions are `x.y.z` and `x.y.z-b.N` only (`packaging/versions.py`). `UpgradeCode` and component ids are fixed for ever in the
source; the product code is made from the full version (UUID 5) and stands on the administrators' page.

### 102.4 Linux

**A .deb with the same idea.** Contents: `/usr/lib/foxsync/foxsync` (the release file) and `foxsync.system`,
`/usr/bin/foxsync` (link to it), `/usr/share/applications/foxsync.desktop` and `foxsync-link.desktop`, icons, copyright and
changelog. `Depends: ca-certificates`, `Recommends: xdg-utils`. Architectures amd64, arm64, armhf (our armv7).

- **No maintainer scripts at all.** Menu and icon caches are refreshed by Debian's own triggers on
  `/usr/share/applications` and `/usr/share/icons/hicolor` (looked up in `desktop-file-utils` and `hicolor-icon-theme`).
  No service is shipped or started, nobody is enrolled, no home folder is touched.
- **First use** as on Windows: menu entry or link, no copy in `~/.local/bin`, so ask, install there, hand over. With a display
  the question is on foxsync's local page (102.5), in a terminal it is asked there. After that the person's own menu entry has
  the same id `foxsync.desktop` and wins over the package's, so there is one entry, not two
  ([desktop entry specification](https://specifications.freedesktop.org/desktop-entry/latest-single/)).
- **`/usr/bin/foxsync` against `~/.local/bin/foxsync`.** Which comes first in PATH differs, so the package's program hands over on every
  command except `version`, `help` and `setup`. It never does as root, nor when the other file belongs to somebody else.
- **Updates** only in the home folder. There is no apt repository, so apt never offers another version. Running from `/usr/bin` with
  updates by dpkg was rejected: every update would need the root password, and the server could not set the version.
- **Version** `0.13.0~b.1`: `~` sorts before the release (tried with `dpkg --compare-versions`). The file name keeps the release's form
  (`foxsync_0.13.0-b.1_amd64.deb`). `apt` refuses an older package unless told to; `dpkg -i` only warns, and stopping it would need a
  maintainer script. It does no harm: the starter installs what the server wants.
- **Uninstall**: `apt remove foxsync` removes the starter; a person's copy goes with `foxsync uninstall` or on the page.
- **Build**: `dpkg-deb --root-owner-group --build` with `SOURCE_DATE_EPOCH`, one compression thread; needs neither root nor fakeroot.
  Two builds are identical; the script sets modes and times itself, so the builder's umask does not show.
- The file name cannot carry the address (dpkg does not pass it on). On Linux it comes from the link, `/etc/foxsync/server` or typing.
- A home folder mounted `noexec` cannot work; setup says so.

**.rpm: not in 0.13.** `rpmbuild` is not installed here and there is no Fedora to test on. The starter needs nothing Debian-specific,
so it can follow; `install.sh` serves these systems meanwhile.

### 102.5 The link

    foxsync://connect/<host>[:<port>]

At most 300 characters, only `a-z 0-9 . - :` after `connect/`, one optional `/` at the end (browsers may add it). No `%`, query,
user name or second path part, always https, never this computer itself. No code, name or secret: links end up in histories. Not
decoding anything is on purpose: some callers decode the link before they pass it on, and quotes in it can become further
arguments ([registering a URI scheme](https://learn.microsoft.com/previous-versions/windows/internet-explorer/ie-developer/platform-apis/aa767914(v=vs.85))).

Registered as `"...\foxsyncw.exe" link "%1"` and `Exec=".../foxsync" link %u` with `MimeType=x-scheme-handler/foxsync`,
`NoDisplay=true`. `link` takes **exactly one** argument, no flags, and does one thing: open the local page at the question. More
arguments, or anything that does not match, opens the page with "This link is not a foxsync link", without repeating it.
A link within 5 s of the last one is dropped, and only one page server is started at a time (`ui-start.lock`), so a website
cannot pile up tabs or programs.
A person's registration (`HKCU\Software\Classes`) wins over the MSI's
([HKEY_CLASSES_ROOT](https://learn.microsoft.com/windows/win32/sysinfo/hkey-classes-root-key)). It is written by `install-desktop`, and by
the tray and the page when missing, like the Apps entry (section 89); uninstall removes it if it points to this program.

| State | The page after the link |
|---|---|
| not connected | "Connect this computer to **foxsync.example.org**? Only go on if you started this yourself on that website." Connect, Cancel |
| connected, same server | the overview |
| connected, other server | "This computer is connected to A. The link was for B. Nothing was changed." Without a button that changes it |
| approval waiting for another server | the question again; Connect starts over |

**The address from a link is not saved and not contacted before Connect.** Today `gui --server` saves it, and an open
walkthrough goes there by itself (`Onboarding.Follow`), so `link` must not use it. The page gets the address as a parameter
(`/connect-to?server=...`), checks it again and calls the existing `setup/start`.

What a hostile website can still do: make the browser ask whether to open foxsync, and after that have the person press
Connect for a wrong server. **A hostile server does not stop at "ask for approval": it can approve the computer by itself,
so one Connect is a complete connection.** It learns the computer's name, the address it comes from and its hardware
hashes, sees what the computer then uploads only encrypted, gets no login of another server and cannot install programs
(signature, floor). The right server is refused afterwards until the address is changed (section 91). It could imitate our
website and ask for the recovery key, which the real web app never does; so the question shows the host whole, in ASCII
(`xn--` stays visible), and the pages are to stress its end and keep naming the server.

A running foxsync needs nothing new: `EnsureServer` finds the running page (a starter's page server and a person's own
never serve for each other).

For the release notes of 0.13: going back to 0.12 and uninstalling there leaves `foxsync-link.desktop` and its line in
`mimeapps.list`; a link then does nothing that can be seen.

### 102.6 Server and pages

All below `/agent/`, which every server already lets through its Access rules, so **no server needs a change in Cloudflare**.

| Route | Answers |
|---|---|
| `GET /agent/setup/windows.exe` | `foxsyncw-windows-amd64.exe` of the target version, as `foxsync-setup-<host>.exe` |
| `GET /agent/setup/windows.msi` | `foxsync-<version>.msi` |
| `GET /agent/setup/linux-{amd64,arm64,armhf}.deb` | `foxsync_<version>_<arch>.deb` |
| `GET /agent/setup/info.json` | version, and per file: name, size, sha256, product code |

- The host is the one of the request, checked with `SAFE_ORIGIN` as for `install.sh`.
  Headers: `content-disposition: attachment; filename="..."`, `application/octet-stream`, `x-content-type-options: nosniff`,
  `cache-control: no-cache`, `etag`, `content-length`.
- The version is the one `resolveLatest` gives a computer without a channel. Without its `installers.json` there is no download at
  all, the `.exe` included: an older program has no setup in it.
- `HEAD` and `If-None-Match` are answered. Range requests are not: a part cannot be checked, so the whole file comes with 200 and
  `accept-ranges: none`.
- **The MSI and .deb files must not be in `manifest.json`.** Released agents refuse a manifest with a file name they do not know
  (`fileRE` in `ParseManifest`): every computer would stop updating. They get their own
  `agent/<version>/installers.json` (`{"kind":"installers","version",...,"files":{name:{"sha256","size"}}}`) with `.sig`, same key. An
  agent that is handed it as a manifest refuses it for the same reason. A version without it: 404 `no_installer`, and the page shows
  only what exists.
- **The Worker checks the file itself here.** Agents and scripts check the sha256 after the download; a person's browser does not.
  The stream also runs through `crypto.DigestStream`, and the last piece is held back until the hash equals the signed one;
  otherwise the download breaks off and an error is logged. A good result is remembered per `etag` in the isolate; a size that is not the signed one is
  refused before anything is sent. (R2 keeps
  only MD5 unless the upload named a sha256.)

**Pages.** `InstallCommands` (Getting started, Devices) becomes: one button "Download for Windows" or "Download for Linux (.deb)"
for the system in use, the others below, "Already installed? **Connect this computer**" (the link), and "Use a terminal instead"
closed. Next to the Windows button, before the click: what SmartScreen will show and what to press. A web page cannot know whether
foxsync is installed, so under the link stands: "Nothing happened? Install foxsync first." The invitation needs no new text:
after the sign-in people land on Getting started.

**Administrators**: Admin, Installers: the MSI, the ready `msiexec` line with this server's address, Intune settings, policy
value, product code, uninstall in two parts, AppLocker note, checksums. `foxsync admin installers` prints the same.

**Checking a file by hand.** `Get-FileHash` or `sha256sum` against the page, which only proves that the download is whole. For more: `installers.json` or
`manifest.json` with its `.sig`, `openssl pkeyutl -verify -rawin`, and the public key **from the repository, not from the server**.
The release notes on GitHub list the same sums. Windows itself shows "unknown publisher"; our signature is not one it knows.

### 102.7 Release

`release.sh`, after the binaries and before the signing: `installers.sh <dist/agent/<version>> <version> <key> <public key>` builds the
MSI and three .debs from exactly the files there, writes and signs `installers.json`, checks all of it (below) and only then puts it
beside the programs. All times in a release come from the commit (`SOURCE_DATE_EPOCH` overrides). Upload order: files, `installers.json.sig`,
`installers.json`, then the manifests as today. Without `wixl` it stops; `--no-installers` is for tests and refused with `--upload`.
`linux-manifest.sh` and `pruneOldReleases` need no change (the latter goes by folder). Everything is built on this machine.

### 102.8 Tests

On Linux, every run:
- file names, links and addresses as tables plus fuzzing (quotes, `%`, `..`, spaces, 10,000 characters, user@host, `localhost`, other alphabets);
- `InstallInto` against a local Worker: fresh, repair, same version, server older than installed, wrong signature, below the floor,
  download cut off (nothing changed), folder not writable;
- link: nothing is saved or contacted before Connect (the test server counts requests), a connected computer is unchanged;
- handover: with and without own copy, as root, foreign owner, never in a circle;
- the MSI's tables with `msiinfo` (secure property, conditions, no custom action but type 51, no service or Run key), the program in
  it equals the release file; the .deb likewise, without maintainer scripts, unpacked with `dpkg-deb -x`
  (`check-installers.py`); every pair of versions upgrading or refused, from the built tables (`e2e-installers.sh`);
- Worker: names, headers, a changed byte in R2 breaks the download, an old agent still reads `manifest.json`.

On the rented Windows computer, without changing the machine and without a restart (`check-windows.py --setup`):
- `setup --server <local Worker> --yes`, repair, uninstall, in the test account, with the release's very files and Defender watching for
  five minutes as in section 81; then `--update-from` the last release, because the update now also registers the link;
- Defender's scan of the .exe (under the setup name) and the MSI; `msiexec /a` (unpacks without installing) and the tables read by Windows itself;
- the registered link command with good and bad links.

The MSI really installed, upgraded, refused and removed is `check-windows-msi.py` (`scripts/windows/msi.py`; not yet run). It
changes the machine, so it refuses to start where anything of a foxsync MSI is, and only reads the account's own foxsync.

It cannot show there: the window and SmartScreen as a person sees them, the tray, sign-in, an account without
administrator rights, the MSI really installed (that changes the machine), AppLocker, Intune. **The MSI therefore needs one run on a
Windows machine of our own** before it is published: install silently with `SERVER`, two ordinary accounts, upgrade without `SERVER`,
uninstall, policy value. A person does the download with Edge and Firefox once per release that changes setup. Intune stays
untested until somebody has it; the page says "not yet tested by us" until then.

**A release with any Defender finding is not published**, and the answer to one is a change in what the program does or a report
to Microsoft, never a disguise.

### 102.9 Risks

1. **Defender.** A downloaded, unsigned program that installs programs, a task and a Run key is what 52.6 and 81 were about. Tested
   first, before the pages are built. If it fails and an honest change does not help, the .exe waits for code signing and `install.ps1` stays.
2. **SmartScreen** will stop some people at every release. Only signing changes that.
3. **Companies expect** that uninstalling removes everything and that AppLocker is no problem. Both are said openly.
4. `wixl` ignores what it does not know. So the tables are tested, not the source.
5. The handover starts another program. Wrong, it goes round in circles or runs a stranger's file as root. Hence its own tests.

### 102.10 Not in the first version

.rpm, apt repository, Flatpak, MSIX, winget, Arm Windows; running from Program Files with updates by the administrator; removing
people's copies with the MSI; ADMX templates (the one value is documented); enrolling without a person; choosing the folder;
translated installers; preset names or profiles.

### 102.11 Work packages

Agreed first, so that three can work at once: the link's form, `foxsync setup [--server <origin>] [--yes]`, `foxsync link <url>`, the local
page `/connect-to?server=<host>`, `foxsync.system`, the registry values, `installers.json`, the routes.

**A. Program** (`agent/`)
1. `internal/release/install.go` (`InstallInto`), `internal/setup` (steps, states, address sources, file name), `cmd/foxsync/setup.go`.
2. `internal/setup/dialog_windows.go`, shortcut and PATH (`internal/desktop`), manifest resource in `cmd/foxsync/gen`.
3. `internal/link`, registration in `internal/desktop` (both systems) and its removal; `localui` (policy address, `/connect-to`).
4. `internal/platform/handover.go`; policy and starter in doctor. Test: `e2e-setup.sh`.

**B. Server and pages** (`worker/`, `ui/`)
1. `worker/src/setupFiles.ts`, routing in `index.ts`, `test/setup-files.test.ts`.
2. `InstallCommands` moves from `ui.tsx` to `ui/src/views/Install.tsx`; `ui/src/views/ConnectTo.tsx`; `views/admin/Installers.tsx`; `ui/tests/install.mjs`.
3. `cmd/foxsync/admin_installers.go`, docs/DEPLOY.md, README.

**C. Packages, release, Windows** (`packaging/`, `agent/scripts/`)
1. `packaging/windows/foxsync.wxs`, `packaging/deb/`, `agent/scripts/installers.sh`, `check-installers.py`.
2. `release.sh`, `e2e-release-lib.sh`.
3. `check-windows.py --setup`, `scripts/windows/setup.py`; the list for the run by hand in docs/windows-test-plan.md.

Order: A1 and C3 first and together, up to **the Defender test of `setup --yes`; it decides whether the .exe goes on**. Meanwhile B1 and
C1, which do not depend on it. Then A2-A4 and B2-B3, last C2 and the run on our own Windows machine. With two builders, C goes to A (C3) and B (C1, C2).
