// evilkey is an e2e test double for a hostile server (docs/DESIGN.md section 31): it makes a master key the way a
// server that wants to read new profiles would, and wraps it to a device's public key. It prints one JSON object
// {"key_id", "wrapped", "code"} and never the key itself. The e2e scenario inserts that into the local test database.
//
//	evilkey <path of a device.key file>
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"foxsync/internal/crypt"

	"filippo.io/age"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: evilkey <device.key>")
		os.Exit(2)
	}
	b, err := os.ReadFile(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	id, err := age.ParseX25519Identity(strings.TrimSpace(string(b)))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	mk, _ := crypt.NewMasterKey()
	kid, _ := crypt.NewKeyID()
	w, err := crypt.WrapMasterKey(mk, id.Recipient().String())
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code, _ := crypt.KeyCheckCode(kid, mk)
	out, _ := json.Marshal(map[string]string{"key_id": kid, "wrapped": w, "code": code})
	fmt.Println(string(out))
}
