package hwid

import (
	"encoding/hex"
	"regexp"
	"strings"
	"unicode"
)

// The reasons a value is rejected. They never repeat the value.
const (
	whyEmpty   = "empty"
	whyZero    = "all one character"
	whyShort   = "too short"
	whyKnown   = "known filler text"
	whyGarbled = "not a readable value"
	whyShared  = "multicast or all zeros"
	whyLocal   = "made-up address (locally administered)"
)

// normalise brings a value to the one form that is hashed, so that both systems give the same
// hash for the same part. A non-empty why means the value identifies nothing.
func normalise(r Reading) (Kind, string, string) {
	switch r.Kind {
	case NIC:
		v, why := normaliseMAC(r.Value)
		return NIC, v, why
	case SystemUUID:
		v, why := normaliseUUID(r.Value)
		return SystemUUID, v, why
	case DiskID:
		v, why := normaliseDiskID(r.Value)
		return DiskID, v, why
	case Disk:
		s := clean(r.Value)
		// Windows names some NVMe disks by their identifier, written "0025_3851_2345_6789."
		if underscoreID.MatchString(s) {
			v, why := normaliseDiskID(s)
			return DiskID, v, why
		}
		if r.ATA {
			s = clean(decodeATA(s))
		}
		v, why := normaliseSerial(s)
		return Disk, v, why
	default:
		v, why := normaliseSerial(clean(r.Value))
		return r.Kind, v, why
	}
}

var underscoreID = regexp.MustCompile(`^(?:[0-9A-Fa-f]{4}_){3}(?:(?:[0-9A-Fa-f]{4}_){4})?[0-9A-Fa-f]{4}\.?$`)

// clean cuts at the first NUL and removes the blanks around a string.
func clean(s string) string {
	s, _, _ = strings.Cut(s, "\x00")
	return strings.TrimSpace(s)
}

// decodeATA undoes the form older Windows drivers give for ATA serial numbers: the 20 bytes written
// as 40 hex digits, with the two characters of every pair swapped. Anything else is returned as is:
// no serial number of an ATA disk is 40 characters long.
func decodeATA(s string) string {
	if len(s) != 40 {
		return s
	}
	b, err := hex.DecodeString(s)
	if err != nil {
		return s
	}
	for i := 0; i+1 < len(b); i += 2 {
		b[i], b[i+1] = b[i+1], b[i]
	}
	for _, c := range b {
		if c != 0 && (c < 0x20 || c > 0x7e) {
			return s
		}
	}
	return string(b)
}

func normaliseMAC(s string) (string, string) {
	b, err := hex.DecodeString(strings.NewReplacer(":", "", "-", "", " ", "").Replace(s))
	if err != nil || len(b) != 6 {
		return "", whyGarbled
	}
	if b[0]&1 != 0 || string(b) == "\x00\x00\x00\x00\x00\x00" {
		return "", whyShared
	}
	if b[0]&2 != 0 {
		return "", whyLocal
	}
	return hex.EncodeToString(b), ""
}

func normaliseUUID(s string) (string, string) {
	h := strings.ToLower(strings.NewReplacer("-", "", "{", "", "}", "").Replace(clean(s)))
	if b, err := hex.DecodeString(h); err != nil || len(b) != 16 {
		return "", whyGarbled
	}
	if oneCharacter(h) {
		return "", whyZero
	}
	v := h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
	if v == "03000200-0400-0500-0006-000700080009" {
		return "", whyKnown
	}
	return v, ""
}

func normaliseDiskID(s string) (string, string) {
	h := strings.ToLower(clean(s))
	h = strings.TrimPrefix(h, "eui.")
	h = strings.NewReplacer("_", "", ".", "", "-", "", " ", "").Replace(h)
	if b, err := hex.DecodeString(h); err != nil || (len(b) != 8 && len(b) != 16) {
		return "", whyGarbled
	}
	if oneCharacter(h) {
		return "", whyZero
	}
	return h, ""
}

// fillers are written without blanks and punctuation, as letters() leaves them.
var fillers = map[string]bool{
	"TOBEFILLEDBYOEM": true, "DEFAULTSTRING": true, "NOTSPECIFIED": true, "NOTAPPLICABLE": true,
	"NOTAVAILABLE": true, "SYSTEMSERIALNUMBER": true, "BASEBOARDSERIALNUMBER": true,
	"CHASSISSERIALNUMBER": true, "SERIALNUMBER": true, "UNKNOWN": true, "INVALID": true,
	"NONE": true, "OEM": true, "123456": true, "1234567": true, "12345678": true,
	"123456789": true, "1234567890": true, "0123456789": true, "0123456789ABCDEF": true,
}

func letters(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return -1
	}, s)
}

// normaliseSerial: upper case, no blanks, no closing full stop.
func normaliseSerial(s string) (string, string) {
	for _, r := range s {
		if r != ' ' && (r < 0x20 || r > 0x7e) {
			return "", whyGarbled
		}
	}
	v := strings.TrimRight(strings.ToUpper(strings.Join(strings.Fields(s), "")), ".")
	l := letters(v)
	switch {
	case v == "":
		return "", whyEmpty
	case fillers[l]:
		return "", whyKnown
	case l == "" || oneCharacter(l):
		return "", whyZero
	case len(v) < 6:
		return "", whyShort
	}
	return v, ""
}

func oneCharacter(s string) bool {
	return s != "" && strings.Count(s, s[:1]) == len(s)
}
