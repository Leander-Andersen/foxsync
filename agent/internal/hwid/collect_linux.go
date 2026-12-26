package hwid

import (
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"
)

func scan() (Computer, error) {
	c := scanLinux("/", permanentAddress)
	c.Elevated = os.Geteuid() == 0
	return c, nil
}

// scanLinux reads the tree under root (tests give a made-up one).
func scanLinux(root string, perm func(string) ([]byte, error)) Computer {
	l := linux{root: root}
	var c Computer
	for _, f := range []string{"run/systemd/container", ".dockerenv", "run/.containerenv"} {
		if _, err := os.Stat(filepath.Join(root, f)); err == nil {
			c.Virtual = "container"
		}
	}
	if c.Virtual == "" {
		vendor, _ := l.text("sys/class/dmi/id/sys_vendor")
		product, _ := l.text("sys/class/dmi/id/product_name")
		c.Virtual = virtualBy(vendor, product)
	}
	c.Readings = append(c.Readings,
		l.value(SystemUUID, "firmware", "sys/class/dmi/id/product_uuid"),
		l.value(Board, "firmware", "sys/class/dmi/id/board_serial"))
	c.Readings = append(c.Readings, l.cards(perm)...)
	c.Readings = append(c.Readings, l.disks()...)
	return c
}

type linux struct{ root string }

// text reads a small file; sysfs files are never larger than a page.
func (l linux) text(path string) (string, error) {
	f, err := os.Open(filepath.Join(l.root, path))
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 4096))
	return strings.TrimRight(string(b), "\n"), err
}

// unreadable says why a read failed, without the path or any content.
func unreadable(err error) string {
	switch {
	case errors.Is(err, fs.ErrPermission):
		return "needs administrator rights"
	case errors.Is(err, fs.ErrNotExist):
		return "not there"
	}
	return "reading failed"
}

func (l linux) value(k Kind, where, path string) Reading {
	v, err := l.text(path)
	if err != nil {
		return Reading{Kind: k, Where: where, Unread: unreadable(err)}
	}
	return Reading{Kind: k, Where: where, Value: v}
}

// resolve follows the links of a sysfs path and returns the real path below root.
func (l linux) resolve(path string) (string, error) {
	root, err := filepath.EvalSymlinks(l.root)
	if err != nil {
		return "", err
	}
	p, err := filepath.EvalSymlinks(filepath.Join(root, path))
	if err != nil {
		return "", err
	}
	return filepath.Rel(root, p)
}

// removable tells whether the device or anything it hangs on can be pulled out (USB, Thunderbolt).
func (l linux) removable(device string) bool {
	for d := device; d != "." && d != "/"; d = filepath.Dir(d) {
		if v, err := l.text(filepath.Join(d, "removable")); err == nil && v == "removable" {
			return true
		}
	}
	return false
}

// predictable names of USB cards carry the whole address: enx001122334455
var nameWithAddress = regexp.MustCompile(`^(en|wl|ww)x[0-9a-f]{12}`)

func shownName(n string) string {
	if m := nameWithAddress.FindStringSubmatch(n); m != nil {
		return m[1] + "x…"
	}
	return n
}

func (l linux) cards(perm func(string) ([]byte, error)) []Reading {
	entries, err := os.ReadDir(filepath.Join(l.root, "sys/class/net"))
	if err != nil {
		return []Reading{{Kind: NIC, Where: "network", Unread: unreadable(err)}}
	}
	var out []Reading
	for _, e := range entries {
		base := "sys/class/net/" + e.Name()
		device, err := l.resolve(base + "/device")
		if err != nil {
			continue // no hardware behind it: loopback, bridge, VPN
		}
		r := Reading{Kind: NIC, Where: shownName(e.Name())}
		bus, _ := os.Readlink(filepath.Join(l.root, device, "subsystem"))
		switch bus = filepath.Base(bus); {
		case bus != "pci" && bus != "platform" && bus != "sdio":
			r.LeftOut = "not built in (" + bus + ")"
		case l.removable(device):
			r.LeftOut = "removable"
		}
		mac, err := perm(e.Name())
		switch {
		case err != nil:
			r.Unread, r.LeftOut = "the driver gives no permanent address", ""
		default:
			r.Value = hex.EncodeToString(mac)
		}
		out = append(out, r)
	}
	if len(out) == 0 {
		out = append(out, Reading{Kind: NIC, Where: "network", Unread: "no network card found"})
	}
	return out
}

var noDisk = regexp.MustCompile(`^(loop|ram|zram|dm-|md|sr|fd|nbd|rbd)`)

func (l linux) disks() []Reading {
	entries, err := os.ReadDir(filepath.Join(l.root, "sys/block"))
	if err != nil {
		return []Reading{{Kind: Disk, Where: "disks", Unread: unreadable(err)}}
	}
	var out []Reading
	for _, e := range entries {
		name := e.Name()
		base := "sys/block/" + name
		if noDisk.MatchString(name) {
			continue
		}
		if _, err := os.Stat(filepath.Join(l.root, base, "device")); err != nil {
			continue // a virtual block device
		}
		path, err := l.resolve(base)
		if err != nil {
			continue
		}
		leftOut := ""
		if v, _ := l.text(base + "/removable"); v == "1" {
			leftOut = "removable"
		} else if strings.Contains("/"+path, "/usb") {
			leftOut = "on USB"
		} else if l.removable(path) {
			leftOut = "removable"
		}
		add := func(rs ...Reading) {
			for _, r := range rs {
				if r.Unread == "" {
					r.LeftOut = leftOut
				}
				out = append(out, r)
			}
		}
		switch {
		case strings.HasPrefix(name, "nvme"):
			if t, err := l.text(base + "/device/transport"); err == nil && t != "pcie" {
				leftOut = "network disk"
			}
			add(l.value(Disk, name, base+"/device/serial"))
			// which of these Windows shows is what the trial has to find out
			for _, f := range []string{"eui", "nguid", "wwid"} {
				v, err := l.text(base + "/" + f)
				if err != nil || (f == "wwid" && !strings.HasPrefix(v, "eui.")) {
					continue
				}
				add(Reading{Kind: DiskID, Where: name, Value: v})
			}
		case strings.HasPrefix(name, "sd"):
			r := Reading{Kind: Disk, Where: name}
			page, err := l.text(base + "/device/vpd_pg80")
			if err == nil {
				r.Value, err = parseVPD80([]byte(page))
			}
			if err != nil {
				r.Unread = unreadable(err)
			}
			add(r)
		case strings.HasPrefix(name, "mmcblk"):
			if t, _ := l.text(base + "/device/type"); t == "SD" {
				leftOut = "memory card"
			}
			add(l.value(Disk, name, base+"/device/serial"))
		default:
			add(l.value(Disk, name, base+"/serial"))
		}
	}
	if len(out) == 0 {
		out = append(out, Reading{Kind: Disk, Where: "disks", Unread: "no disk found"})
	}
	return out
}

// permanentAddress asks the driver for the address the card was made with (ETHTOOL_GPERMADDR,
// open to every user).
func permanentAddress(name string) ([]byte, error) {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	defer unix.Close(fd)
	var request struct { // struct ethtool_perm_addr with room for the longest address
		cmd, size uint32
		data      [32]byte
	}
	request.cmd, request.size = unix.ETHTOOL_GPERMADDR, uint32(len(request.data))
	var ifr struct { // struct ifreq
		name [unix.IFNAMSIZ]byte
		data unsafe.Pointer
		_    [24]byte
	}
	if len(name) >= len(ifr.name) {
		return nil, unix.EINVAL
	}
	copy(ifr.name[:], name)
	ifr.data = unsafe.Pointer(&request)
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), unix.SIOCETHTOOL, uintptr(unsafe.Pointer(&ifr))); errno != 0 {
		return nil, errno
	}
	if request.size > uint32(len(request.data)) {
		return nil, unix.EINVAL
	}
	return append([]byte(nil), request.data[:request.size]...), nil
}
