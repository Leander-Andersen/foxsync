## 107. A release for Linux only

`release.sh <version> --linux-only` makes a release whose signed `manifest.json` lists no Windows program and whose
`installers.json` lists no MSI. That the manifest has none is what makes it a Linux release; there is no flag beside it.

Windows (the user agent `foxsync-agent/<v> (windows; …)`, install.ps1 as `foxsync-install (windows)`, the
`/agent/setup/windows.*` routes) is answered from the releases that have Windows programs, as if the others did not
exist: the manifest and its signature, the target headers, the channel's version, the minimum for uploads (section 58),
the installers. With none, the manifest is 404: fail closed, never a Linux manifest. Linux is answered from all of them.

- An administrator who locks a Linux-only version: Windows stays on its channel's newest, and the Updates page says so.
  The lock still lowers the minimum for Windows, never raises it.
- A computer's system is its user agent's (`devices.agent_os`, migration 0031). One that has not connected since is held
  to the lower of the two minimums.
- Pruning keeps what either system is served.

Scenario: `scripts/e2e-linuxonly.sh`.
