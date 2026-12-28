// Package diag is the diagnostics module (DESIGN section 101): a person who said yes to it lets this computer tell
// the developer which step failed, how often, and nothing about what was in it.
//
// The types in this file are the privacy rule: an Event holds numbers and values of closed lists, never a string, so
// no error message, path, name or address can be put in it. TestEventHoldsNoText keeps it that way. The same lists
// are in worker/src/diag/fields.ts, which drops whatever is not in them.
package diag

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

type (
	Step    uint8
	Code    uint8
	Browser uint8
	Kind    uint8
	OS      uint8
	Arch    uint8
)

const (
	StepStart Step = iota
	StepKey
	StepSync
	StepPush
	StepPull
	StepApply
	StepFirstTransfer
	StepMerge
	StepLogin
	StepUpdateCheck
	StepUpdateInstall
)

const (
	CodeOther Code = iota
	CodeCrashed
	CodeOffline
	CodeTimeout
	CodeServerError
	CodeRefused
	CodeLoginRefused
	CodeAccountDisabled
	CodeTooOld
	CodeQuota
	CodeDiskFull
	CodeNoPermission
	CodeBlocked
	CodeProgramMissing
	CodeProgramChanged
	CodeFileMissing
	CodeFileUnreadable
	CodeDBLocked
	CodeDBDamaged
	CodeBrowserRunning
	CodeChangedMeanwhile
	CodeKeyMissing
	CodeBadDownload
	CodeConflict
	CodeSlow
)

const (
	KindNone Kind = iota
	KindPref
	KindBookmark
	KindLook
	KindExtension
	KindExtensionData
	KindKeyedJSON
	KindFile
	KindDatabase
)

const (
	BrowserNone Browser = iota
	BrowserFirefox
	BrowserWaterfox
	BrowserChromium
	BrowserChrome
	BrowserBrave
	BrowserVivaldi
	BrowserEdge
	BrowserOpera
	BrowserOperaGX
)

const (
	OSOther OS = iota
	OSLinux
	OSWindows
)

const (
	ArchOther Arch = iota
	ArchAMD64
	ArchARM64
	ArchARM
)

var (
	stepNames    = []string{"start", "key", "sync", "push", "pull", "apply", "first_transfer", "merge", "login", "update_check", "update_install"}
	codeNames    = []string{"other", "crashed", "offline", "timeout", "server_error", "refused", "login_refused", "account_disabled", "too_old", "quota", "disk_full", "no_permission", "blocked", "program_missing", "program_changed", "file_missing", "file_unreadable", "db_locked", "db_damaged", "browser_running", "changed_meanwhile", "key_missing", "bad_download", "conflict", "slow"}
	kindNames    = []string{"", "pref", "bookmark", "look", "extension", "extension-data", "keyed-json", "file", "database"}
	browserNames = []string{"none", "firefox", "waterfox", "chromium", "chrome", "brave", "vivaldi", "edge", "opera", "operagx"}
	osNames      = []string{"other", "linux", "windows"}
	archNames    = []string{"other", "amd64", "arm64", "arm"}
)

func name(list []string, i uint8) []byte {
	if int(i) >= len(list) {
		i = 0
	}
	return []byte(list[i])
}

// index is the place of s in the list, 0 (the list's "nothing / other") when it is not in it.
func index(list []string, s string) uint8 {
	for i, v := range list {
		if v == s {
			return uint8(i)
		}
	}
	return 0
}

func (v Step) MarshalText() ([]byte, error)    { return name(stepNames, uint8(v)), nil }
func (v Code) MarshalText() ([]byte, error)    { return name(codeNames, uint8(v)), nil }
func (v Kind) MarshalText() ([]byte, error)    { return name(kindNames, uint8(v)), nil }
func (v Browser) MarshalText() ([]byte, error) { return name(browserNames, uint8(v)), nil }
func (v OS) MarshalText() ([]byte, error)      { return name(osNames, uint8(v)), nil }
func (v Arch) MarshalText() ([]byte, error)    { return name(archNames, uint8(v)), nil }
func (v *Step) UnmarshalText(b []byte) error   { *v = Step(index(stepNames, string(b))); return nil }
func (v *Code) UnmarshalText(b []byte) error   { *v = Code(index(codeNames, string(b))); return nil }
func (v *Kind) UnmarshalText(b []byte) error   { *v = Kind(index(kindNames, string(b))); return nil }
func (v *Browser) UnmarshalText(b []byte) error {
	*v = Browser(index(browserNames, string(b)))
	return nil
}
func (v *OS) UnmarshalText(b []byte) error   { *v = OS(index(osNames, string(b))); return nil }
func (v *Arch) UnmarshalText(b []byte) error { *v = Arch(index(archNames, string(b))); return nil }

// ParseBrowser is the browser family of a mapping ("" and anything unknown: none).
func ParseBrowser(s string) Browser { return Browser(index(browserNames, s)) }

// ParseKind is a conflict's rule kind (merge.RuleKindOf).
func ParseKind(s string) Kind { return Kind(index(kindNames, s)) }

// Version is a foxsync version as numbers: 0.12.0, 0.12.0-b.7, 0.2.0-dev.
type Version struct {
	Major, Minor, Patch, Beta uint16
	Dev                       bool
}

var versionRE = regexp.MustCompile(`^(\d{1,4})\.(\d{1,4})\.(\d{1,4})(-b\.(\d{1,3})|-dev)?$`)

func ParseVersion(s string) Version {
	m := versionRE.FindStringSubmatch(s)
	if m == nil {
		return Version{}
	}
	n := func(x string) uint16 { v, _ := strconv.Atoi(x); return uint16(v) }
	return Version{Major: n(m[1]), Minor: n(m[2]), Patch: n(m[3]), Beta: n(m[5]), Dev: m[4] == "-dev"}
}

func (v Version) MarshalText() ([]byte, error) {
	s := fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch)
	switch {
	case v.Dev:
		s += "-dev"
	case v.Beta > 0:
		s += fmt.Sprintf("-b.%d", v.Beta)
	}
	return []byte(s), nil
}
func (v *Version) UnmarshalText(b []byte) error { *v = ParseVersion(string(b)); return nil }

// OSVersion is the system's version number without any distribution or build name: 10.0.26100, 7.0.14.
type OSVersion struct{ Major, Minor, Build uint32 }

// ParseOSVersion reads the numbers a release string starts with and drops the rest ("7.0.14-26-pve" is 7.0.14).
func ParseOSVersion(s string) OSVersion {
	var n [3]uint32
	for i, part := range strings.SplitN(strings.TrimSpace(s), ".", 3) {
		end := 0
		for end < len(part) && part[end] >= '0' && part[end] <= '9' {
			end++
		}
		v, err := strconv.ParseUint(part[:end], 10, 32)
		if err != nil {
			break
		}
		n[i] = uint32(v)
		if end < len(part) {
			break
		}
	}
	return OSVersion{n[0], n[1], n[2]}
}

func (v OSVersion) MarshalText() ([]byte, error) {
	return []byte(fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Build)), nil
}
func (v *OSVersion) UnmarshalText(b []byte) error { *v = ParseOSVersion(string(b)); return nil }

// Event is everything one report says. The computer is known to the server from its login.
type Event struct {
	Time       int64     `json:"time"` // unix seconds of the last time it happened
	Version    Version   `json:"version"`
	OS         OS        `json:"os"`
	OSVersion  OSVersion `json:"os_version"`
	Arch       Arch      `json:"arch"`
	Browser    Browser   `json:"browser"`
	Step       Step      `json:"step"`
	Code       Code      `json:"code"`
	Kind       Kind      `json:"kind,omitempty"` // conflicts: the kind of what differs
	Count      uint32    `json:"count"`
	DurationMS uint64    `json:"duration_ms,omitempty"`
	Files      uint64    `json:"files,omitempty"`
	Bytes      uint64    `json:"bytes,omitempty"`
	MemoryMB   uint32    `json:"memory_mb,omitempty"`
	// ID lets the server drop a report it already has. A random number and the count, hashed: it says nothing about
	// the person or the computer.
	ID uint64 `json:"id,omitempty"`
}

// round keeps two leading digits: sizes and counts say how big, not which.
func round(n uint64) uint64 {
	p := uint64(1)
	for n/p >= 100 {
		p *= 10
	}
	return (n + p/2) / p * p
}
