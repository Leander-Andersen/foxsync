package policy

import (
	_ "embed"
	"strings"
)

//go:embed chromium_acts.txt
var chromiumActsText string

var chromiumActs = nameSet(chromiumActsText)

// chromiumActWords catch what a new browser version adds of the same kind (chromium_acts.txt).
var chromiumActWords = wordSet(`clear delete deleted deletion wipe purge erase discard discarding retention consent consented
	accepted optin opted enroll enrolled upload donation gemini glic copilot genai ai compose contextual cashback`)

// ChromiumActs says whether a setting does something to data when switched on: deletes, closes or discards, sends
// content to a service, or consents. Such a setting never arrives from another computer. Unlike a secret, what an older
// agent stored of it is carried on unchanged (snapshot.CarryChromiumPrefs): removing it would switch it off there.
func ChromiumActs(name string) bool {
	for n := name; ; {
		if chromiumActs[n] {
			return true
		}
		i := strings.LastIndexByte(n, '.')
		if i < 0 {
			break
		}
		n = n[:i]
	}
	for _, w := range nameWords(name) {
		if chromiumActWords[w] {
			return true
		}
	}
	return false
}

// A default for all sites: "allow" of these gives nothing away, every other "allow" is a consent, and "until the browser
// closes" (4) deletes.
var chromiumHarmlessAllow = wordSet("cookies javascript images sound popups")

const chromiumSiteDefaults = "profile.default_content_setting_values."

// ChromiumHeld judges a value of a setting that travels: one that is never sent and, where the profile has it, never
// overwritten. Either it reads like something private (ChromiumValueBlocked), or it is a default for all sites that
// allows or deletes.
func ChromiumHeld(name, txt string) bool {
	if kind, ok := strings.CutPrefix(name, chromiumSiteDefaults); ok && (txt == "4" || txt == "1" && !chromiumHarmlessAllow[kind]) {
		return true
	}
	return ChromiumValueBlocked(txt)
}
