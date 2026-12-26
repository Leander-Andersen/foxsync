package hwid

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLinuxTree(t *testing.T) {
	root := t.TempDir()
	write := func(path, text string) {
		p := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	link := func(from, to string) {
		p := filepath.Join(root, from)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		rel, err := filepath.Rel(filepath.Dir(p), filepath.Join(root, to))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(rel, p); err != nil {
			t.Fatal(err)
		}
	}
	card := func(name, device, bus string) {
		link("sys/class/net/"+name+"/device", device)
		write(device+"/vendor", "x")
		link(device+"/subsystem", "sys/bus/"+bus)
		write("sys/bus/"+bus+"/x", "")
	}
	card("enp3s0", "sys/devices/pci0/0000:03:00.0", "pci")
	card("enx001122334455", "sys/devices/pci0/usb1/1-1", "usb")
	card("enp9s0", "sys/devices/pci0/dock/0000:09:00.0", "pci")
	write("sys/devices/pci0/dock/removable", "removable\n")
	write("sys/class/net/lo/address", "00:00:00:00:00:00")

	disk := func(name, path, device string) {
		write(path+"/removable", "0\n")
		link("sys/block/"+name, path)
		link(path+"/device", device)
	}
	disk("sda", "sys/devices/pci0/ata1/block/sda", "sys/devices/pci0/ata1/target")
	write("sys/devices/pci0/ata1/target/vpd_pg80", "\x00\x80\x00\x10S4EVNF0M123456X ")
	write("sys/devices/pci0/ata1/target/model", "Disk A")
	disk("sdb", "sys/devices/pci0/usb2/block/sdb", "sys/devices/pci0/usb2/target")
	write("sys/devices/pci0/usb2/target/vpd_pg80", "\x00\x80\x00\x0aUSBDISK123")
	disk("nvme0n1", "sys/devices/pci0/nvme/nvme0/nvme0n1", "sys/devices/pci0/nvme/nvme0")
	write("sys/devices/pci0/nvme/nvme0/serial", "S649NL0T123456      \n")
	write("sys/devices/pci0/nvme/nvme0/transport", "pcie\n")
	write("sys/devices/pci0/nvme/nvme0/nvme0n1/eui", "00 25 38 51 23 45 67 89\n")
	write("sys/devices/pci0/nvme/nvme0/nvme0n1/wwid", "eui.0025385123456789\n")
	write("sys/devices/virtual/block/loop0/removable", "0")
	link("sys/block/loop0", "sys/devices/virtual/block/loop0")
	write("sys/class/dmi/id/sys_vendor", "Maker\n")
	write("sys/class/dmi/id/product_uuid", "12345678-1234-5678-9abc-def011223344\n")

	c := scanLinux(root, func(name string) ([]byte, error) {
		if name == "enp9s0" {
			return nil, errors.New("no")
		}
		return []byte{0xf4, 0xa4, 0x75, 1, 2, 3}, nil
	})
	if c.Virtual != "" {
		t.Error("virtual:", c.Virtual)
	}
	var got []string
	for _, p := range Build("s", c.Readings) {
		got = append(got, strings.TrimRight(string(p.Kind)+"|"+p.Where+"|"+string(p.State)+"|"+p.Why, "|"))
	}
	want := []string{
		"system-uuid|firmware|ok",
		"board|firmware|not readable|not there",
		"nic|enp3s0|ok",
		"nic|enp9s0|not readable|the driver gives no permanent address",
		"nic|enx…|not used|not built in (usb)",
		"disk|nvme0n1|ok",
		"disk-id|nvme0n1|ok", // eui and wwid are one value
		"disk|sda|ok",
		"disk|sdb|not used|on USB",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	write("run/systemd/container", "lxc")
	if scanLinux(root, noAddress).Virtual != "container" {
		t.Error("container not recognised")
	}
}

func noAddress(string) ([]byte, error) { return nil, errors.New("no") }
