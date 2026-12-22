package doctor

import (
	"slices"
	"strings"
	"time"

	"foxsync/internal/state"
)

// This file is the one place that says what ends a failure (the table of DESIGN section 60). Anything not in the table
// does not end one.

type failKind int

const (
	fPush       failKind = iota // an upload round failed
	fSync                       // bringing changes in (a sync, first transfer or bookmark apply) failed
	fPoll                       // asking the server about a profile failed
	fKeyLookup                  // the profile's key could not be looked up
	fMissingKey                 // this computer lacks the profile's key
	fGuard                      // the other browser opened the profile
	fFile                       // a file could not be read and was left out
	fQuota                      // a usage limit refused this copy's upload
	fTooOld                     // the server refuses uploads from this version
	fSettings                   // the sync settings could not be fetched
	fKeyRefresh                 // the keys could not be refreshed
	fReport                     // a report to the server failed
	fUpdate                     // the update check failed
	fEngine                     // foxsync could not start syncing
	fDisabled                   // the account is switched off
	fUnlisted                   // a profile is missing from the browser's list
	fOther                      // everything else: nothing ends it
)

type okKind int

const (
	okPush         okKind = iota // an upload round of a copy went through
	okSync                       // a sync of a copy went through and left nothing unapplied
	okPoll                       // the server answered a poll about a copy
	okDrained                    // an upload round of a copy left nothing waiting
	okCommitted                  // something of a copy was committed on the server
	okContact                    // the server answered anything
	okSettings                   // the sync settings were fetched again
	okKeyRefresh                 // the keys were refreshed again
	okUpdate                     // an update check finished
	okEngine                     // syncing started
	okEnabled                    // the account is switched on again
	okListed                     // the profile is in the browser's list again
	okKeyArrived                 // the key arrived
	okGuardCleared               // the cross-browser flag was cleared or the files restored
	okFileRead                   // the file can be read again
	okStarted                    // the background sync started, with a version
)

var endedBy = map[failKind][]okKind{
	fPush:       {okPush, okSync},
	fSync:       {okSync},
	fPoll:       {okPoll, okPush, okSync},
	fKeyLookup:  {okPoll, okPush, okSync},
	fMissingKey: {okKeyArrived, okPush, okSync},
	fGuard:      {okGuardCleared, okSync},
	fFile:       {okFileRead},
	fQuota:      {okDrained, okCommitted},
	fTooOld:     {okCommitted, okStarted},
	fSettings:   {okSettings},
	fKeyRefresh: {okKeyRefresh},
	fReport:     {},
	fUpdate:     {okUpdate},
	fEngine:     {okEngine},
	fDisabled:   {okEnabled},
	fUnlisted:   {okListed},
	fOther:      {},
}

// ofCopy: the failure belongs to one profile in one browser, and only a success of that same copy ends it.
func ofCopy(k failKind) bool { return k <= fQuota }

// ofServerCall: a request of the computer to the server; when it got no answer (or a 5xx one), any later answer ends it.
func ofServerCall(k failKind) bool { return k >= fSettings && k <= fEngine }

type failure struct {
	kind            failKind
	at              time.Time
	line            int // position in the log, -1: not from the log
	profile, family string
	file, version   string
	network         bool
	msg             string
}

type success struct {
	kind            okKind
	at              time.Time
	line            int // position in the log, -1: a recorded time
	profile, family string
	file, version   string
}

// ends is the table applied. variants is how many copies of the profile are linked on this computer.
func ends(f failure, s success, variants int) bool {
	if !slices.Contains(endedBy[f.kind], s.kind) && !(f.network && ofServerCall(f.kind) && s.kind == okContact) {
		return false
	}
	switch {
	case f.line >= 0 && s.line >= 0:
		if s.line <= f.line {
			return false
		}
	case s.at.Unix() <= f.at.Unix(): // the log has whole seconds
		return false
	}
	switch {
	case ofCopy(f.kind):
		// an older background sync does not name the browser on its lines
		if s.profile != f.profile || s.family != f.family && !(s.family == "" && variants <= 1) {
			return false
		}
		return f.kind != fFile || s.file == f.file
	case f.kind == fUnlisted:
		return s.profile == f.profile
	case s.kind == okStarted:
		return s.version != "" && f.version != "" && s.version != f.version
	}
	return true
}

// failureOf reads a warning or error line of the log.
func failureOf(i int, l logLine) failure {
	f := failure{kind: fOther, at: l.at, line: i, profile: l.profile, family: l.family, version: l.installed, network: l.network, msg: l.msg}
	is := func(k failKind, msgs ...string) {
		if slices.Contains(msgs, l.msg) {
			f.kind = k
		}
	}
	starts := func(k failKind, prefix string) {
		if strings.HasPrefix(l.msg, prefix) {
			f.kind = k
		}
	}
	is(fPush, "push failed", "push (conflict) failed")
	is(fSync, "sync failed", "sync (conflict) failed", "first transfer failed", "bookmark apply failed")
	is(fPoll, "poll failed")
	is(fKeyLookup, "key lookup failed")
	starts(fQuota, "sync failed: ")
	starts(fMissingKey, "profile skipped: this device does not have its encryption key")
	starts(fGuard, "linked profile was last opened by the other browser")
	starts(fGuard, "could not restore native files")
	starts(fTooOld, "uploads refused")
	starts(fSettings, "sync settings check failed")
	is(fKeyRefresh, "key refresh failed")
	is(fReport, "variant report failed", "base report failed")
	is(fUpdate, "update check failed")
	is(fEngine, "cannot open engine")
	starts(fDisabled, "the account of this device is disabled")
	starts(fUnlisted, "a synced profile is no longer in the browser's profile list")
	if rest, ok := strings.CutPrefix(l.msg, "skipped "); ok && l.profile != "" {
		if name, _, found := strings.Cut(rest, ": "); found {
			f.kind, f.file = fFile, name
		}
	}
	return f
}

// successesOf reads what a line of the log proves.
func successesOf(i int, l logLine) []success {
	var out []success
	add := func(kinds ...okKind) {
		for _, k := range kinds {
			out = append(out, success{kind: k, at: l.at, line: i, profile: l.profile, family: l.family, version: l.version})
		}
	}
	round := func(k okKind) {
		add(k, okContact)
		if l.status == "pushed" || l.status == "merged" {
			add(okCommitted)
		}
	}
	has := func(prefix string) bool { return strings.HasPrefix(l.msg, prefix) }
	switch {
	case l.msg == "synced" || has("pushed while running"): // says what went up, not that everything came in
		round(okPush)
	case has("applied remote changes") || has("first transfer finished") || has("synced bookmarks added to the profile"):
		round(okSync)
	case has("syncing again after a problem") || has("first round since the start went through"):
		if l.round == "sync" {
			round(okSync)
		} else {
			round(okPush)
		}
	case has("sync settings check works again"):
		add(okSettings, okContact)
	case has("key refresh works again"):
		add(okKeyRefresh, okContact)
	case l.msg == "update check" || has("update available") || has("agent updated"):
		add(okUpdate)
	case l.msg == "engine ready":
		add(okEngine)
	case has("the account is enabled again"):
		add(okEnabled)
	case has("profile listed in the browser's profile list again"):
		add(okListed)
	case has("encryption key available"):
		add(okKeyArrived)
	case has("cross-browser flag cleared") || has("native files restored"):
		add(okGuardCleared)
	case l.msg == "daemon started":
		add(okStarted)
	default:
		if name, ok := strings.CutPrefix(l.msg, "file can be read again and is synced: "); ok {
			add(okFileRead)
			out[len(out)-1].file = name
		}
	}
	return out
}

func successes(lines []logLine) []success {
	var out []success
	for i, l := range lines {
		out = append(out, successesOf(i, l)...)
	}
	return out
}

// recorded are the successes of one profile copy that are kept in the state (state.NoteGood). A time later than now was
// written by a clock that was wrong and proves nothing.
func recorded(st *state.State, m state.Mapping, now time.Time) []success {
	var out []success
	for name, kind := range map[string]okKind{"push": okPush, "sync": okSync, "poll": okPoll, "drain": okDrained} {
		ms := st.Time("good"+name, m.Key())
		if at := time.UnixMilli(ms); ms > 0 && !at.After(now) {
			out = append(out, success{kind: kind, at: at, line: -1, profile: m.LogicalID, family: m.Family},
				success{kind: okContact, at: at, line: -1})
		}
	}
	return out
}

func ended(f failure, ok []success, variants int) bool {
	return slices.ContainsFunc(ok, func(s success) bool { return ends(f, s, variants) })
}
