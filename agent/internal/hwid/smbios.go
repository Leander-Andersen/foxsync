package hwid

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
)

// SMBIOS is what the trial needs from the firmware tables. UUID and BoardSerial are raw values.
type SMBIOS struct {
	Vendor, Product string // of the system; used to recognise a virtual machine
	UUID            string
	BoardSerial     string
}

var errSMBIOS = errors.New("the firmware table is damaged")

// parseRawSMBIOS reads the RawSMBIOSData block of GetSystemFirmwareTable('RSMB'):
// four bytes (calling method, major, minor, DMI revision), the table length, the table.
func parseRawSMBIOS(b []byte) (SMBIOS, error) {
	if len(b) < 8 {
		return SMBIOS{}, errSMBIOS
	}
	major, minor := b[1], b[2]
	n := binary.LittleEndian.Uint32(b[4:8])
	if uint64(n) > uint64(len(b)-8) {
		return SMBIOS{}, errSMBIOS
	}
	return parseSMBIOSTable(b[8:8+int(n)], major, minor)
}

// parseSMBIOSTable walks the structures: type, length, handle, the rest of the formatted area,
// then the strings, each ended by a zero byte, and one more zero byte.
func parseSMBIOSTable(t []byte, major, minor byte) (SMBIOS, error) {
	var out SMBIOS
	var sawSystem, sawBoard bool
	for len(t) >= 4 {
		kind, length := t[0], int(t[1])
		if length < 4 || length > len(t) {
			return out, errSMBIOS
		}
		area := t[:length]
		var strs []string
		i := length
		for {
			j := i
			for j < len(t) && t[j] != 0 {
				j++
			}
			if j >= len(t) {
				return out, errSMBIOS
			}
			if j == i { // the empty string ends the list; a structure without strings has two zeros
				i = j + 1
				if len(strs) == 0 {
					if i >= len(t) || t[i] != 0 {
						return out, errSMBIOS
					}
					i++
				}
				break
			}
			if len(strs) < 255 {
				strs = append(strs, string(t[i:j]))
			}
			i = j + 1
		}
		str := func(offset int) string {
			if offset >= len(area) {
				return ""
			}
			if k := int(area[offset]); k >= 1 && k <= len(strs) {
				return strs[k-1]
			}
			return ""
		}
		switch {
		case kind == 1 && !sawSystem:
			sawSystem = true
			out.Vendor, out.Product = str(4), str(5)
			if len(area) >= 24 {
				out.UUID = smbiosUUID(area[8:24], major, minor)
			}
		case kind == 2 && !sawBoard:
			sawBoard = true
			out.BoardSerial = str(7)
		case kind == 127:
			return out, nil
		}
		t = t[i:]
	}
	return out, nil
}

// smbiosUUID writes the 16 bytes as Linux and Windows print them: from SMBIOS 2.6 on, the first
// three fields are little-endian.
func smbiosUUID(u []byte, major, minor byte) string {
	b := append([]byte(nil), u...)
	if major > 2 || (major == 2 && minor >= 6) {
		b[0], b[1], b[2], b[3] = b[3], b[2], b[1], b[0]
		b[4], b[5] = b[5], b[4]
		b[6], b[7] = b[7], b[6]
	}
	h := hex.EncodeToString(b)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}
