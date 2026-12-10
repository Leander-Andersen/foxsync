// Package release implements signed agent releases and self-update (DESIGN section 5, 6.1, 13).
//
// A release is a manifest (agent/manifest.json in the blobs bucket) plus a detached ed25519
// signature over the exact manifest bytes (agent/manifest.json.sig, base64 of the raw 64-byte
// signature). The verification key is compiled into the agent from pubkey.pem; while that file is
// the committed placeholder, self-update is disabled.
package release

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

//go:embed pubkey.pem
var embeddedPEM []byte

var (
	// ErrPlaceholderKey: the release signing key has not been generated yet, so nothing can be verified.
	ErrPlaceholderKey = errors.New("release signing key is not configured (placeholder pubkey); self-update is disabled")
	ErrBadSignature   = errors.New("release manifest signature is invalid")
	ErrDowngrade      = errors.New("the release is older than the installed version (use --allow-downgrade to install it anyway)")
	ErrNoFile         = errors.New("the release has no binary for this architecture")
)

// ParsePublicKey parses an ed25519 public key in PEM (PKIX, "PUBLIC KEY"). Text without a PEM
// block (the committed placeholder) yields ErrPlaceholderKey.
func ParsePublicKey(b []byte) (ed25519.PublicKey, error) {
	blk, _ := pem.Decode(b)
	if blk == nil {
		if bytes.Contains(b, []byte("PLACEHOLDER")) || len(bytes.TrimSpace(stripComments(b))) == 0 {
			return nil, ErrPlaceholderKey
		}
		return nil, errors.New("release public key: no PEM block")
	}
	if blk.Type != "PUBLIC KEY" {
		return nil, fmt.Errorf("release public key: unexpected PEM type %q", blk.Type)
	}
	k, err := x509.ParsePKIXPublicKey(blk.Bytes)
	if err != nil {
		return nil, fmt.Errorf("release public key: %w", err)
	}
	ek, ok := k.(ed25519.PublicKey)
	if !ok {
		return nil, errors.New("release public key is not ed25519")
	}
	return ek, nil
}

func stripComments(b []byte) []byte {
	var out []byte
	for _, l := range bytes.Split(b, []byte("\n")) {
		if !bytes.HasPrefix(bytes.TrimSpace(l), []byte("#")) {
			out = append(append(out, l...), '\n')
		}
	}
	return out
}

// EmbeddedKey is the compiled-in verification key (ErrPlaceholderKey until the owner generates one).
func EmbeddedKey() (ed25519.PublicKey, error) { return ParsePublicKey(embeddedPEM) }

// EncodeSignature is the on-disk/on-wire form of a signature.
func EncodeSignature(sig []byte) string { return base64.StdEncoding.EncodeToString(sig) + "\n" }

// Verify checks a detached signature (base64 of the raw signature) over the exact manifest bytes.
func Verify(pub ed25519.PublicKey, manifest, sigB64 []byte) error {
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sigB64)))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return ErrBadSignature
	}
	if !ed25519.Verify(pub, manifest, sig) {
		return ErrBadSignature
	}
	return nil
}

type FileInfo struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// Manifest is agent/manifest.json.
type Manifest struct {
	Version     string              `json:"version"`
	Files       map[string]FileInfo `json:"files"`
	MinVersion  string              `json:"min_version,omitempty"`
	PublishedAt string              `json:"published_at,omitempty"`
}

var (
	versionRE = regexp.MustCompile(`^([0-9]+)\.([0-9]+)\.([0-9]+)(?:-([0-9A-Za-z.]{1,32}))?$`)
	fileRE    = regexp.MustCompile(`^(foxsync-linux-[a-z0-9]{1,16}|foxsync-windows-amd64\.exe|foxsyncw-windows-amd64\.exe)$`)
	shaRE     = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

const maxBinary = 256 << 20

// ParseManifest validates a manifest. It does not verify the signature.
func ParseManifest(b []byte) (*Manifest, error) {
	if len(b) > 64<<10 {
		return nil, errors.New("manifest too large")
	}
	var m Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("manifest json: %w", err)
	}
	if !versionRE.MatchString(m.Version) {
		return nil, fmt.Errorf("manifest: bad version %q", m.Version)
	}
	if m.MinVersion != "" && !versionRE.MatchString(m.MinVersion) {
		return nil, fmt.Errorf("manifest: bad min_version %q", m.MinVersion)
	}
	if len(m.Files) == 0 || len(m.Files) > 16 {
		return nil, errors.New("manifest: bad file list")
	}
	for name, f := range m.Files {
		if !fileRE.MatchString(name) || !shaRE.MatchString(f.SHA256) || f.Size <= 0 || f.Size > maxBinary {
			return nil, fmt.Errorf("manifest: bad entry %q", name)
		}
	}
	return &m, nil
}

// FileName is this machine's release file name (foxsync-linux-amd64, -arm64, -armv7).
func FileName() string {
	if runtime.GOOS == "windows" {
		return WindowsFile
	}
	return fileFor(runtime.GOARCH)
}

// WindowsFile is the release file of the 64-bit Windows build (the only Windows target).
const WindowsFile = "foxsync-windows-amd64.exe"

// WindowsGUIFile is the window-less build of the same program (linked with -H windowsgui); it is installed as
// foxsyncw.exe next to foxsync.exe and updated together with it.
const WindowsGUIFile = "foxsyncw-windows-amd64.exe"

// companionOf is the second release file that must be installed with name ("" = none): the Windows console program
// comes with its window-less twin.
func companionOf(name string) string {
	if name == WindowsFile {
		return WindowsGUIFile
	}
	return ""
}

// magicOK checks the first bytes of a downloaded release file: a Windows program starts with "MZ", the others are ELF.
func magicOK(name string, head []byte) bool {
	if strings.HasSuffix(name, ".exe") {
		return len(head) >= 2 && head[0] == 'M' && head[1] == 'Z'
	}
	return len(head) >= 4 && string(head[:4]) == "\x7fELF"
}

func fileFor(goarch string) string {
	if goarch == "arm" {
		goarch = "armv7"
	}
	return "foxsync-linux-" + goarch
}

// Compare orders two versions: negative if a < b. A pre-release is older than its release
// (0.2.0-dev < 0.2.0); pre-release identifiers compare numerically when both are numbers, else as text.
func Compare(a, b string) (int, error) {
	pa, err := parseVersion(a)
	if err != nil {
		return 0, err
	}
	pb, err := parseVersion(b)
	if err != nil {
		return 0, err
	}
	for i := 0; i < 3; i++ {
		if pa.n[i] != pb.n[i] {
			if pa.n[i] < pb.n[i] {
				return -1, nil
			}
			return 1, nil
		}
	}
	switch {
	case pa.pre == "" && pb.pre == "":
		return 0, nil
	case pa.pre == "":
		return 1, nil
	case pb.pre == "":
		return -1, nil
	}
	ia, ib := strings.Split(pa.pre, "."), strings.Split(pb.pre, ".")
	for i := 0; i < len(ia) && i < len(ib); i++ {
		na, ea := strconv.Atoi(ia[i])
		nb, eb := strconv.Atoi(ib[i])
		var c int
		switch {
		case ea == nil && eb == nil:
			c = cmpInt(na, nb)
		case ea == nil:
			c = -1
		case eb == nil:
			c = 1
		default:
			c = strings.Compare(ia[i], ib[i])
		}
		if c != 0 {
			return c, nil
		}
	}
	return cmpInt(len(ia), len(ib)), nil
}

func cmpInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

type version struct {
	n   [3]int
	pre string
}

func parseVersion(s string) (version, error) {
	m := versionRE.FindStringSubmatch(s)
	if m == nil {
		return version{}, fmt.Errorf("bad version %q", s)
	}
	var v version
	for i := 0; i < 3; i++ {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return version{}, fmt.Errorf("bad version %q", s)
		}
		v.n[i] = n
	}
	v.pre = m[4]
	return v, nil
}

// IsDev: a development build (version has a -dev style pre-release); never auto-updates.
func IsDev(v string) bool {
	m := versionRE.FindStringSubmatch(v)
	return m == nil || strings.HasPrefix(m[4], "dev")
}

// SHA256Hex of data.
func SHA256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}
