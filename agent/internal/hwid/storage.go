package hwid

import (
	"bytes"
	"encoding/binary"
	"errors"
)

// Numbers of the Windows storage interface (winioctl.h). They are here, not in the Windows file,
// so that the parsers are tested on every system.
const (
	ioctlStorageQueryProperty = 0x002D1400

	storageDeviceProperty                  = 0
	storageAdapterProtocolSpecificProperty = 49

	protocolTypeNvme           = 3
	nvmeDataTypeIdentify       = 1
	nvmeIdentifyCNSController  = 1
	protocolSpecificDataLength = 40 // ten 32-bit fields of STORAGE_PROTOCOL_SPECIFIC_DATA
	nvmeIdentifyLength         = 4096

	busUnknown  = 0x00
	busAtapi    = 0x02
	busAta      = 0x03
	bus1394     = 0x04
	busUSB      = 0x07
	busISCSI    = 0x09
	busSata     = 0x0b
	busSD       = 0x0c
	busVirtual  = 0x0e
	busFileDisk = 0x0f
	busSpaces   = 0x10
	busNvme     = 0x11
	busNvmeof   = 0x14
)

var errStorage = errors.New("the answer of the storage driver is damaged")

type storageDevice struct {
	Removable bool
	Bus       uint32
	Model     string
	Serial    string // raw
}

// parseStorageDeviceDescriptor reads a STORAGE_DEVICE_DESCRIPTOR: Version, Size, DeviceType,
// DeviceTypeModifier, RemovableMedia, CommandQueueing, then the offsets of the vendor, product,
// revision and serial strings, BusType and RawPropertiesLength.
func parseStorageDeviceDescriptor(b []byte) (storageDevice, error) {
	const header = 36
	var d storageDevice
	if len(b) < header {
		return d, errStorage
	}
	size := binary.LittleEndian.Uint32(b[4:8])
	if size < header {
		return d, errStorage
	}
	if uint64(size) < uint64(len(b)) {
		b = b[:size]
	}
	d.Removable = b[10] != 0
	d.Bus = binary.LittleEndian.Uint32(b[28:32])
	str := func(at int) string {
		off := binary.LittleEndian.Uint32(b[at : at+4])
		if off < header || uint64(off) >= uint64(len(b)) {
			return ""
		}
		s := b[off:]
		if i := bytes.IndexByte(s, 0); i >= 0 {
			s = s[:i]
		}
		return string(s)
	}
	d.Model = clean(str(16))
	d.Serial = str(24)
	return d, nil
}

// nvmeIdentifyQuery is the input, and the room for the answer, of the query for the NVMe
// Identify Controller data: STORAGE_PROPERTY_QUERY with a STORAGE_PROTOCOL_SPECIFIC_DATA.
func nvmeIdentifyQuery() []byte {
	b := make([]byte, 8+protocolSpecificDataLength+nvmeIdentifyLength)
	for i, v := range []uint32{
		storageAdapterProtocolSpecificProperty, 0, // PropertyStandardQuery
		protocolTypeNvme, nvmeDataTypeIdentify, nvmeIdentifyCNSController, 0,
		protocolSpecificDataLength, nvmeIdentifyLength,
	} {
		binary.LittleEndian.PutUint32(b[4*i:], v)
	}
	return b
}

// parseNvmeIdentify reads the STORAGE_PROTOCOL_DATA_DESCRIPTOR that answers it (Version, Size,
// STORAGE_PROTOCOL_SPECIFIC_DATA) and returns the controller's serial number, bytes 4 to 23 of
// the Identify data: what Linux shows in /sys/class/nvme/*/serial.
func parseNvmeIdentify(b []byte) (string, error) {
	if len(b) < 8+protocolSpecificDataLength {
		return "", errStorage
	}
	p := b[8:]
	off := uint64(binary.LittleEndian.Uint32(p[16:20])) // from the start of the specific data
	length := uint64(binary.LittleEndian.Uint32(p[20:24]))
	if off < protocolSpecificDataLength || length < 24 || off+24 > uint64(len(p)) {
		return "", errStorage
	}
	return string(p[off+4 : off+24]), nil
}

// parseVPD80 reads the SCSI "unit serial number" page Linux keeps in device/vpd_pg80.
func parseVPD80(b []byte) (string, error) {
	if len(b) < 4 || b[1] != 0x80 {
		return "", errStorage
	}
	n := int(binary.BigEndian.Uint16(b[2:4]))
	if n > len(b)-4 {
		return "", errStorage
	}
	return string(b[4 : 4+n]), nil
}
