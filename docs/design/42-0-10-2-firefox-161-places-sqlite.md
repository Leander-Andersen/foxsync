## 42. 0.10.2 Firefox 161 places.sqlite (user_version 88)

Firefox 161 writes places.sqlite with `PRAGMA user_version = 88`; the allowlist only had 86, so synced bookmarks waited
("places.sqlite has a schema foxsync does not know yet") on Firefox 161 profiles. 88 was verified against the official
Firefox 161.0.1 build with `scripts/e2e-firefox.sh` (`FOXSYNC_FIREFOX_BIN=<unpacked tarball>/firefox`, 15/15) and added to
`places.KnownSchemas`. Schema differences 86 to 88: `moz_historyvisits.userContextId INTEGER NOT NULL DEFAULT 0` (new),
`moz_origins` UNIQUE column order. ESR 153 (86) passes the same scenario unchanged.

