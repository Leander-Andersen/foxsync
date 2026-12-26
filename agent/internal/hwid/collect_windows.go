package hwid

import (
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// Only documented interfaces, all asked as the ordinary user who runs foxsync:
// GetSystemFirmwareTable, IOCTL_STORAGE_QUERY_PROPERTY on a handle opened without access rights,
// GetIfTable2Ex and SetupAPI.

func scan() (Computer, error) {
	c := Computer{Elevated: windows.GetCurrentProcessToken().IsElevated()}
	s, err := firmware()
	if err != nil {
		for _, k := range []Kind{SystemUUID, Board} {
			c.Readings = append(c.Readings, Reading{Kind: k, Where: "firmware", Unread: err.Error()})
		}
	} else {
		c.Virtual = virtualBy(s.Vendor, s.Product)
		c.Readings = append(c.Readings,
			Reading{Kind: SystemUUID, Where: "firmware", Value: s.UUID},
			Reading{Kind: Board, Where: "firmware", Value: s.BoardSerial})
	}
	c.Readings = append(c.Readings, cards()...)
	c.Readings = append(c.Readings, disks()...)
	return c, nil
}

var procGetSystemFirmwareTable = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetSystemFirmwareTable")

func firmware() (SMBIOS, error) {
	const rsmb = 0x52534D42 // 'RSMB'
	failed := errors.New("Windows gave no firmware table")
	if err := procGetSystemFirmwareTable.Find(); err != nil {
		return SMBIOS{}, failed
	}
	n, _, _ := procGetSystemFirmwareTable.Call(rsmb, 0, 0, 0)
	if n == 0 || n > 1<<20 {
		return SMBIOS{}, failed
	}
	b := make([]byte, n)
	got, _, _ := procGetSystemFirmwareTable.Call(rsmb, 0, uintptr(unsafe.Pointer(&b[0])), n)
	if got == 0 || got > n {
		return SMBIOS{}, failed
	}
	return parseRawSMBIOS(b[:got])
}

func windowsWhy(err error) string {
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return "needs administrator rights"
	}
	var errno windows.Errno
	if errors.As(err, &errno) {
		return fmt.Sprintf("Windows error %d", uint32(errno))
	}
	return "reading failed"
}

func disks() []Reading {
	var out []Reading
	for i := 0; i < 64; i++ { // the numbers can have gaps
		where := fmt.Sprintf("drive %d", i)
		path, err := windows.UTF16PtrFromString(fmt.Sprintf(`\\.\PhysicalDrive%d`, i))
		if err != nil {
			continue
		}
		// access 0: enough to ask about the device, no right to read or write what is on it
		h, err := windows.CreateFile(path, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			continue
		}
		if err != nil {
			out = append(out, Reading{Kind: Disk, Where: where, Unread: windowsWhy(err)})
			continue
		}
		out = append(out, drive(h, where)...)
		windows.CloseHandle(h)
	}
	if len(out) == 0 {
		out = append(out, Reading{Kind: Disk, Where: "disks", Unread: "no disk found"})
	}
	return out
}

func drive(h windows.Handle, where string) []Reading {
	query := make([]byte, 12) // STORAGE_PROPERTY_QUERY: StorageDeviceProperty, PropertyStandardQuery
	buf := make([]byte, 8192)
	var n uint32
	err := windows.DeviceIoControl(h, ioctlStorageQueryProperty, &query[0], uint32(len(query)), &buf[0], uint32(len(buf)), &n, nil)
	if err != nil || n > uint32(len(buf)) {
		return []Reading{{Kind: Disk, Where: where, Unread: windowsWhy(err)}}
	}
	d, err := parseStorageDeviceDescriptor(buf[:n])
	if err != nil {
		return []Reading{{Kind: Disk, Where: where, Unread: err.Error()}}
	}
	if d.Model != "" {
		where += " (" + d.Model + ")"
	}
	leftOut := ""
	switch {
	case d.Removable:
		leftOut = "removable"
	case d.Bus == busUSB || d.Bus == bus1394:
		leftOut = "on USB or FireWire"
	case d.Bus == busSD:
		leftOut = "memory card"
	case d.Bus == busISCSI || d.Bus == busNvmeof:
		leftOut = "network disk"
	case d.Bus == busVirtual || d.Bus == busFileDisk || d.Bus == busSpaces:
		leftOut = "virtual disk"
	}
	ata := d.Bus == busAta || d.Bus == busSata || d.Bus == busAtapi
	out := []Reading{{Kind: Disk, Where: where, Value: d.Serial, ATA: ata, LeftOut: leftOut}}
	if d.Bus != busNvme {
		return out
	}
	// For NVMe the answer above may be an identifier instead of the serial number: ask the
	// controller too.
	q := nvmeIdentifyQuery()
	r := Reading{Kind: Disk, Where: where + " controller", LeftOut: leftOut}
	err = windows.DeviceIoControl(h, ioctlStorageQueryProperty, &q[0], uint32(len(q)), &q[0], uint32(len(q)), &n, nil)
	switch {
	case err != nil:
		r.Unread, r.LeftOut = windowsWhy(err), ""
	case n > uint32(len(q)):
		r.Unread, r.LeftOut = errStorage.Error(), ""
	default:
		if r.Value, err = parseNvmeIdentify(q[:n]); err != nil {
			r.Unread, r.LeftOut = err.Error(), ""
		}
	}
	return append(out, r)
}

// flags of MIB_IF_ROW2.InterfaceAndOperStatusFlags
const (
	hardwareInterface = 1 << 0
	filterInterface   = 1 << 1
	connectorPresent  = 1 << 2

	mediumBluetooth = 10
)

type netDevice struct {
	instance string // like PCI\VEN_8086&DEV_...
	removal  uint32 // CM_REMOVAL_POLICY_*, 0 unknown
}

func cards() []Reading {
	var table *windows.MibIfTable2
	if err := windows.GetIfTable2Ex(windows.MibIfTableNormal, &table); err != nil {
		return []Reading{{Kind: NIC, Where: "network", Unread: windowsWhy(err)}}
	}
	defer windows.FreeMibTable(unsafe.Pointer(table))
	devices := netDevices()
	var out []Reading
	for _, row := range unsafe.Slice(&table.Table[0], table.NumEntries) {
		f := row.InterfaceAndOperStatusFlags
		if f&hardwareInterface == 0 || f&filterInterface != 0 {
			continue // virtual adapters, VPNs, filters
		}
		r := Reading{Kind: NIC, Where: windows.UTF16ToString(row.Description[:])}
		d, known := devices[strings.ToUpper(row.InterfaceGuid.String())]
		bus, _, _ := strings.Cut(d.instance, `\`)
		switch {
		case row.PhysicalMediumType == mediumBluetooth:
			r.LeftOut = "Bluetooth"
		case f&connectorPresent == 0:
			r.LeftOut = "no connector"
		case !known:
			r.LeftOut = "bus not known"
		case !strings.EqualFold(bus, "PCI"):
			r.LeftOut = "not built in (" + strings.ToLower(bus) + ")"
		case d.removal > 1: // 1 = not expected to be removed
			r.LeftOut = "removable"
		}
		if n := row.PhysicalAddressLength; n == 6 {
			r.Value = hex.EncodeToString(row.PermanentPhysicalAddress[:n])
		} else {
			r.Unread, r.LeftOut = "the driver gives no permanent address", ""
		}
		out = append(out, r)
	}
	if len(out) == 0 {
		out = append(out, Reading{Kind: NIC, Where: "network", Unread: "no network card found"})
	}
	return out
}

// netDevices maps the GUID of each network interface to its device, through SetupAPI: the
// driver key of a network device holds NetCfgInstanceId.
func netDevices() map[string]netDevice {
	out := map[string]netDevice{}
	class := windows.GUID{Data1: 0x4d36e972, Data2: 0xe325, Data3: 0x11ce,
		Data4: [8]byte{0xbf, 0xc1, 0x08, 0x00, 0x2b, 0xe1, 0x03, 0x18}} // GUID_DEVCLASS_NET
	set, err := windows.SetupDiGetClassDevsEx(&class, "", 0, windows.DIGCF_PRESENT, 0, "")
	if err != nil {
		return out
	}
	defer set.Close()
	for i := 0; i < 1024; i++ {
		data, err := set.EnumDeviceInfo(i)
		if err != nil {
			if errors.Is(err, windows.ERROR_NO_MORE_ITEMS) {
				break
			}
			continue
		}
		h, err := set.OpenDevRegKey(data, windows.DICS_FLAG_GLOBAL, 0, windows.DIREG_DRV, windows.KEY_QUERY_VALUE)
		if err != nil {
			continue
		}
		key := registry.Key(h)
		guid, _, err := key.GetStringValue("NetCfgInstanceId")
		key.Close()
		if err != nil {
			continue
		}
		var d netDevice
		if d.instance, err = set.DeviceInstanceID(data); err != nil {
			continue
		}
		if v, err := set.DeviceRegistryProperty(data, windows.SPDRP_REMOVAL_POLICY); err == nil {
			d.removal, _ = v.(uint32)
		}
		out[strings.ToUpper(guid)] = d
	}
	return out
}
