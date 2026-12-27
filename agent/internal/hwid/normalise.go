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
	v := hex.EncodeToString(b)
	switch {
	case fillerMACs[v]:
		return "", whyKnown
	case strings.HasPrefix(v, "0000000000"), v == "001122334455", v == "000102030405": // near empty, or counted up
		return "", whyKnown
	}
	return v, ""
}

func normaliseUUID(s string) (string, string) {
	h := strings.ToLower(strings.NewReplacer("-", "", "{", "", "}", "").Replace(clean(s)))
	if b, err := hex.DecodeString(h); err != nil || len(b) != 16 {
		return "", whyGarbled
	}
	if oneCharacter(h) {
		return "", whyZero
	}
	// firmware before SMBIOS 2.6 and after write the first three fields in opposite byte orders
	if fillerUUIDs[h] || fillerUUIDs[swapUUID(h)] {
		return "", whyKnown
	}
	if len(h)-strings.Count(h, "0") <= 2 {
		return "", whyZero // nothing but zeros and a digit or two
	}
	v := h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
	return v, ""
}

// swapUUID turns the byte order of the first three fields of 32 hex digits.
func swapUUID(h string) string {
	out := []byte(h)
	for _, f := range [][2]int{{0, 8}, {8, 12}, {12, 16}} {
		for i, j := f[0], f[1]-2; i < j; i, j = i+2, j-2 {
			out[i], out[i+1], out[j], out[j+1] = out[j], out[j+1], out[i], out[i+1]
		}
	}
	return string(out)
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

// Values that many computers have, so that they identify none. The sources are named where the value is not plain.
var fillerUUIDs = map[string]bool{
	"03000200040005000006000700080009": true, // AMI (FOG)
	"123456781234567890abcddeefaabbcc": true, // FOG
}

var fillerMACs = map[string]bool{
	"888888888788": true, // erased Realtek and others (ETC)
	// OCS Inventory's list
	"0001027d9b1c": true, "0008a1460635": true, "0008a166e21a": true, "0009dd103768": true, "000fea9ae2f0": true,
	"00105a7271f3": true, "00111185088b": true, "101111111111": true, "444553540000": true, "444553540001": true,
	"44455354616f": true,
}

// countedUp recognises serial numbers somebody typed by counting, with or without a few letters before: "123456789",
// "SYS-9876543210", "BSN12345678901234567".
var countedUp = regexp.MustCompile(`^[A-Z]{0,4}(1234567890*|0123456789|1234567|9876543210)[0-9]*$`)

func counted(l string) bool {
	m := countedUp.FindString(l)
	if m == "" {
		return false
	}
	digits := strings.TrimLeft(l, "ABCDEFGHIJKLMNOPQRSTUVWXYZ")
	up, down := 0, 0
	for i := 1; i < len(digits); i++ {
		switch (int(digits[i]) - int(digits[i-1]) + 10) % 10 {
		case 1:
			up++
		case 9:
			down++
		}
	}
	// all but a tail of zeros follows the count
	steps := len(digits) - 1 - (len(digits) - len(strings.TrimRight(digits, "0")))
	return up >= steps || down >= steps
}

// fillers are written without blanks and punctuation, as letters() leaves them.
var fillers = map[string]bool{
	"TOBEFILLEDBYOEM": true, "DEFAULTSTRING": true, "NOTSPECIFIED": true, "NOTAPPLICABLE": true,
	"NOTAVAILABLE": true, "SYSTEMSERIALNUMBER": true, "BASEBOARDSERIALNUMBER": true,
	"CHASSISSERIALNUMBER": true, "SERIALNUMBER": true, "UNKNOWN": true, "INVALID": true,
	"NONE": true, "OEM": true, "123456": true, "1234567": true, "12345678": true,
	"123456789": true, "1234567890": true, "0123456789": true, "0123456789ABCDEF": true,
	// OCS Inventory's list
	"NULLSTRING": true, "IATPASS": true, "SNXXXXXX": true, "SN123456FVGV3I0B8O5N6N7K": true, "TULIPCOMPUTERS": true,
	"123456789000": true, "SERIALNUMBERXXXXXX": true,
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
	// the name of the field where its value should be: "Type2 - Board Serial Number"
	case fillers[l], strings.Contains(l, "SERIALNUMBER"), counted(l):
		return "", whyKnown
	case l == "" || oneCharacter(l), oneCharacter(strings.TrimPrefix(l, "0X")):
		return "", whyZero
	case len(v) < 6:
		return "", whyShort
	}
	return v, ""
}

func oneCharacter(s string) bool {
	return s != "" && strings.Count(s, s[:1]) == len(s)
}
