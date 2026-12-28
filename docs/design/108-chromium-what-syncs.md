# 108. Chromium family: what each browser saves and what can be synced

Investigation for 0.14, no product code. Linux, made-up profiles, browsers from the vendors' own repositories
(checksum verified) unpacked in a scratch folder, headless, one change per start, compared with what a start and a
close alone change.

## Chromium 156 (measured)

| Change | Where it lands | Protection |
|---|---|---|
| bookmark | `Bookmarks` (also `EncryptedBookmarks2`) | plain file, own checksum |
| visited page, typed address | `History` (`urls`, `visits`; typed_count) | readable |
| home page, start page, home button | `Preferences` | MAC (`protection.macs`) |
| search engine | `Preferences` `default_search_provider_data` | MAC |
| dictionary word | `Custom Dictionary.txt` | readable |
| site permission | `Preferences` `profile.content_settings.exceptions.*` | readable |
| zoom | `Preferences` `partition.default_zoom_level` | readable |
| theme / extension asked for by store id (`External Extensions/<id>.json` in the data folder) | installed from the store; id in `Preferences` `extensions.settings.<id>`, `extensions.theme.id` | MAC |
| open tabs | `Sessions_Encrypted` | encrypted |
| form entry | not observed in this run (only `History`) | - |
