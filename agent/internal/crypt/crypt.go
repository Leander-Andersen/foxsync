// Package crypt implements foxsync's end-to-end encryption: key derivation from the account
// master key, content-addressed blob ids, the blob container age(zstd(plaintext)), device key
// pairs and master key wrapping.
package crypt

import (
	"bytes"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"filippo.io/age"
	"filippo.io/age/armor"
	"github.com/klauspost/compress/zstd"
)

const (
	MasterKeySize = 32
	// ChunkSize is the maximum plaintext size of a content blob.
	ChunkSize = 8 << 20
	// MaxManifestSize bounds a decrypted manifest (and any single decrypted blob we accept).
	MaxManifestSize = 128 << 20

	infoBlobKey  = "foxsync v1 blob-id hmac key"
	infoIdentity = "foxsync v1 age x25519 identity"
	recoveryHRP  = "fsrk"
)

type MasterKey [MasterKeySize]byte

func NewMasterKey() (MasterKey, error) {
	var k MasterKey
	_, err := io.ReadFull(rand.Reader, k[:])
	return k, err
}

// Keys are the secrets derived from the master key.
type Keys struct {
	BlobKey   []byte
	Identity  *age.X25519Identity
	Recipient *age.X25519Recipient
}

// DeriveKeys derives blob_key and the account age identity with HKDF-SHA256 (distinct info strings).
func DeriveKeys(m MasterKey) (*Keys, error) {
	blobKey, err := hkdf.Key(sha256.New, m[:], nil, infoBlobKey, 32)
	if err != nil {
		return nil, err
	}
	scalar, err := hkdf.Key(sha256.New, m[:], nil, infoIdentity, 32)
	if err != nil {
		return nil, err
	}
	enc, err := bech32Encode("age-secret-key-", scalar)
	if err != nil {
		return nil, err
	}
	id, err := age.ParseX25519Identity(strings.ToUpper(enc))
	if err != nil {
		return nil, fmt.Errorf("derive identity: %w", err)
	}
	return &Keys{BlobKey: blobKey, Identity: id, Recipient: id.Recipient()}, nil
}

// BlobID is hex(HMAC-SHA256(blob_key, plaintext)).
func (k *Keys) BlobID(plaintext []byte) string {
	h := hmac.New(sha256.New, k.BlobKey)
	h.Write(plaintext)
	return hex.EncodeToString(h.Sum(nil))
}

// encoders pools zstd encoders: creating one per blob costs tens of MB of allocation each time, but
// a long-lived shared encoder would pin that memory in the daemon, so a sync.Pool (freed by the GC
// when idle) it is.
var encoders = sync.Pool{New: func() any {
	enc, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1))
	if err != nil {
		panic("zstd encoder: " + err.Error())
	}
	return enc
}}

// decoders is the same for opening blobs; what a blob may grow to is limited.
var decoders = sync.Pool{New: func() any {
	dec, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(MaxManifestSize))
	if err != nil {
		panic("zstd decoder: " + err.Error())
	}
	return dec
}}

// SealedPrefix is how every sealed blob starts.
const SealedPrefix = "age-encryption.org/"

// SealBlob returns age(zstd(plaintext)) encrypted to the account recipient.
func (k *Keys) SealBlob(plaintext []byte) ([]byte, error) {
	enc := encoders.Get().(*zstd.Encoder)
	z := enc.EncodeAll(plaintext, make([]byte, 0, len(plaintext)/2+1024))
	encoders.Put(enc)
	var buf bytes.Buffer
	buf.Grow(len(z) + len(z)/16 + 512)
	w, err := age.Encrypt(&buf, k.Recipient)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(z); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// OpenBlob decrypts and decompresses a blob and verifies that its HMAC equals wantID, so a
// server cannot substitute content.
func (k *Keys) OpenBlob(wantID string, ct []byte) ([]byte, error) {
	r, err := age.Decrypt(bytes.NewReader(ct), k.Identity)
	if err != nil {
		return nil, fmt.Errorf("decrypt blob: %w", err)
	}
	z := bytes.NewBuffer(make([]byte, 0, len(ct)))
	if _, err := z.ReadFrom(r); err != nil {
		return nil, fmt.Errorf("decrypt blob: %w", err)
	}
	dec := decoders.Get().(*zstd.Decoder)
	pt, err := dec.DecodeAll(z.Bytes(), nil)
	decoders.Put(dec)
	if err != nil {
		return nil, fmt.Errorf("decompress blob: %w", err)
	}
	if len(pt) > MaxManifestSize {
		return nil, errors.New("blob too large")
	}
	if !hmac.Equal([]byte(k.BlobID(pt)), []byte(wantID)) {
		return nil, errors.New("blob content does not match its id")
	}
	return pt, nil
}

// ---- recovery key ----

// EncodeRecovery renders the master key as a printable bech32 string with checksum.
func EncodeRecovery(m MasterKey) string {
	s, _ := bech32Encode(recoveryHRP, m[:])
	// group for readability: fsrk1xxxx-xxxx-...
	return groupString(s, 8)
}

// EncodeRecoveryKey renders a keyring entry as a recovery key that carries its key id:
// bech32("fsrk", ulid(16 bytes) || master key(32 bytes)). The older 32-byte form (EncodeRecovery) has no
// id and is still accepted by DecodeRecoveryKey.
func EncodeRecoveryKey(keyID string, m MasterKey) (string, error) {
	idb, err := ULIDBytes(keyID)
	if err != nil {
		return "", err
	}
	s, err := bech32Encode(recoveryHRP, append(idb[:], m[:]...))
	if err != nil {
		return "", err
	}
	return groupString(s, 8), nil
}

// DecodeRecoveryKey accepts both formats. keyID is "" for the legacy 32-byte form: the caller must
// work out which key of the account it belongs to.
func DecodeRecoveryKey(s string) (keyID string, m MasterKey, err error) {
	hrp, data, err := bech32Decode(s)
	if err != nil {
		return "", m, fmt.Errorf("recovery key: %w", err)
	}
	if hrp != recoveryHRP {
		return "", m, errors.New("recovery key: not a foxsync recovery key")
	}
	switch len(data) {
	case MasterKeySize:
		copy(m[:], data)
		return "", m, nil
	case 16 + MasterKeySize:
		var idb [16]byte
		copy(idb[:], data[:16])
		copy(m[:], data[16:])
		return ulidFromBytes(idb), m, nil
	}
	return "", m, errors.New("recovery key: not a foxsync recovery key")
}

func groupString(s string, n int) string {
	var parts []string
	for len(s) > n {
		parts = append(parts, s[:n])
		s = s[n:]
	}
	parts = append(parts, s)
	return strings.Join(parts, "-")
}

func DecodeRecovery(s string) (MasterKey, error) {
	var m MasterKey
	hrp, data, err := bech32Decode(s)
	if err != nil {
		return m, fmt.Errorf("recovery key: %w", err)
	}
	if hrp != recoveryHRP || len(data) != MasterKeySize {
		return m, errors.New("recovery key: not a foxsync recovery key")
	}
	copy(m[:], data)
	return m, nil
}

// ---- device identity and key wrapping ----

func GenerateDeviceIdentity() (*age.X25519Identity, error) { return age.GenerateX25519Identity() }

// WrapMasterKey encrypts the master key to a device's age recipient; output is armored ASCII.
func WrapMasterKey(m MasterKey, devicePubkey string) (string, error) {
	rcpt, err := age.ParseX25519Recipient(devicePubkey)
	if err != nil {
		return "", fmt.Errorf("device pubkey: %w", err)
	}
	var buf bytes.Buffer
	aw := armor.NewWriter(&buf)
	w, err := age.Encrypt(aw, rcpt)
	if err != nil {
		return "", err
	}
	if _, err := w.Write(m[:]); err != nil {
		return "", err
	}
	if err := w.Close(); err != nil {
		return "", err
	}
	if err := aw.Close(); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func UnwrapMasterKey(wrapped string, id age.Identity) (MasterKey, error) {
	var m MasterKey
	r, err := age.Decrypt(armor.NewReader(strings.NewReader(wrapped)), id)
	if err != nil {
		return m, fmt.Errorf("unwrap master key: %w", err)
	}
	b, err := io.ReadAll(io.LimitReader(r, MasterKeySize+1))
	if err != nil {
		return m, err
	}
	if len(b) != MasterKeySize {
		return m, errors.New("unwrapped key has wrong size")
	}
	copy(m[:], b)
	return m, nil
}

// Fingerprint is the short human-comparable fingerprint of a device's age public key (its
// "age1..." recipient string): the first 80 bits of SHA-256 of the string, base32 (RFC 4648, no
// padding), in groups of four: XXXX-XXXX-XXXX-XXXX. `foxsync enroll` and `foxsync status` print
// it and the GUI asks the owner to type it before sharing the master key. Mirrored in
// ui/src/fingerprint.ts; the two are tested against the same vectors (see crypt_test.go).
func Fingerprint(recipient string) string {
	sum := sha256.Sum256([]byte(recipient))
	s := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(sum[:10])
	return s[0:4] + "-" + s[4:8] + "-" + s[8:12] + "-" + s[12:16]
}

// FingerprintMatches compares a typed fingerprint with the one of recipient, ignoring case,
// dashes and spaces.
func FingerprintMatches(recipient, typed string) bool {
	norm := func(s string) string {
		return strings.ToUpper(strings.NewReplacer("-", "", " ", "", "\t", "").Replace(s))
	}
	return len(norm(typed)) == 16 && subtle.ConstantTimeCompare([]byte(norm(typed)), []byte(norm(Fingerprint(recipient)))) == 1
}
