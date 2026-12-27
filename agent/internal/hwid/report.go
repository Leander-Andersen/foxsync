package hwid

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
)

// Computer is what the system told about this computer.
type Computer struct {
	Elevated bool   // run as root or administrator
	Virtual  string // why this is a virtual machine or a container; empty for a real computer
	Readings []Reading
}

// Scan reads the hardware. It changes nothing and sends nothing.
func Scan() (Computer, error) {
	if madeUp != nil {
		if c, ok := madeUp(); ok {
			return c, nil
		}
	}
	return scan()
}

// madeUp is nil in every release: only a build with the tag foxsynctest (fake_testbuild.go) sets it.
var madeUp func() (Computer, bool)

// virtualBy recognises a virtual machine by the vendor and product texts of its firmware.
func virtualBy(vendor, product string) string {
	v, p := strings.ToLower(clean(vendor)), strings.ToLower(clean(product))
	// Amazon names its bare metal machines the same, but for ".metal" (systemd does the same)
	if strings.Contains(v, "amazon ec2") && !strings.Contains(p, ".metal") {
		return "virtual machine"
	}
	// systemd's list (src/basic/virt.c), and three hosts that name only themselves
	for _, c := range [][2]string{{"digitalocean", "droplet"}, {"hetzner", "vserver"}, {"nutanix", "ahv"}} {
		if strings.Contains(v, c[0]) && strings.Contains(p, c[1]) {
			return "virtual machine"
		}
	}
	for _, s := range []string{"qemu", "vmware", "innotek", "virtualbox", "xen", "parallels", "bochs", "kvm", "google compute engine",
		"openstack", "kubevirt", "alibaba cloud ecs", "apple virtualization", "bhyve", "hyper-v"} {
		if strings.Contains(v, s) || strings.Contains(p, s) {
			return "virtual machine"
		}
	}
	if strings.Contains(v, "microsoft") && strings.Contains(p, "virtual machine") {
		return "virtual machine"
	}
	return ""
}

var kindText = map[Kind]string{
	NIC: "network card", Disk: "disk serial", DiskID: "disk identifier",
	Board: "board serial", SystemUUID: "system UUID",
}

// Print writes the report of `foxsync hardware`.
func Print(w io.Writer, c Computer) {
	fmt.Fprintln(w, "Parts of this computer that could recognise it again. Nothing is sent or saved.")
	fmt.Fprintln(w, "Serial numbers and addresses are not shown: ID is the start of a hash of each.")
	fmt.Fprintln(w)
	if c.Elevated {
		fmt.Fprintln(w, "Run as: administrator (so this does not show what an ordinary user can read)")
	} else {
		fmt.Fprintln(w, "Run as: ordinary user")
	}
	if c.Virtual != "" {
		fmt.Fprintf(w, "This is a %s: foxsync would use none of these parts.\n", c.Virtual)
	}
	fmt.Fprintln(w)
	t := tabwriter.NewWriter(w, 2, 4, 2, ' ', 0)
	fmt.Fprintln(t, "PART\tFROM\tID\tSTATE")
	usable := 0
	for _, p := range Build(TrialSalt, c.Readings) {
		id, state := p.Short(), string(p.State)
		if id == "" {
			id = "-"
		}
		if p.Why != "" {
			state += ": " + p.Why
		}
		if p.State == OK {
			usable++
		}
		fmt.Fprintf(t, "%s\t%s\t%s\t%s\n", kindText[p.Kind], p.Where, id, state)
	}
	t.Flush()
	fmt.Fprintln(w)
	fmt.Fprintf(w, "Usable values: %d\n", usable)
	fmt.Fprintln(w, "On a computer with two systems, run this on both: a part is recognised by both when the")
	fmt.Fprintln(w, "same PART has the same ID. These IDs still point to your hardware: do not publish them.")
}
