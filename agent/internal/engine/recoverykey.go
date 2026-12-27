package engine

import (
	"errors"
	"sort"
	"strings"

	"foxsync/internal/crypt"
	"foxsync/internal/state"
)

// RecoveryErrKind classifies why a recovery key was refused, so the GUI and the terminal prompt can say
// something more useful than the raw error.
type RecoveryErrKind string

const (
	RecoveryTypo         RecoveryErrKind = "typo"          // not a valid bech32 string: checksum, characters or case
	RecoveryNotFoxsync   RecoveryErrKind = "not_foxsync"   // valid bech32, but not a foxsync recovery key
	RecoveryOtherAccount RecoveryErrKind = "other_account" // a real recovery key that does not belong to this account
)

// RecoveryError wraps a refused recovery key. Error() keeps the original text.
type RecoveryError struct {
	Kind RecoveryErrKind
	Err  error
}

func (e *RecoveryError) Error() string { return e.Err.Error() }
func (e *RecoveryError) Unwrap() error { return e.Err }

// FriendlyRecoveryError is the message shown to a person for an error from Unlock / the prompt.
func FriendlyRecoveryError(err error) string {
	var re *RecoveryError
	if errors.As(err, &re) {
		switch re.Kind {
		case RecoveryTypo:
			return "That recovery key has a typing mistake: its checksum does not match. Compare it character by character with the copy you saved. Dashes, spaces and capital letters do not matter."
		case RecoveryNotFoxsync:
			return "That is not a foxsync recovery key. A recovery key starts with fsrk1."
		case RecoveryOtherAccount:
			return "That recovery key is valid, but it belongs to a different account or server than this computer is signed in to. Use the recovery key of this account."
		}
	}
	return sanitize(err)
}

// RecoveryKeyInfo is one recovery key this device can show.
type RecoveryKeyInfo struct {
	KeyID   string `json:"key_id"`
	Primary bool   `json:"primary"`
	Key     string `json:"key"`
}

// RecoveryKeys re-derives the recovery key of every key in this device's keyring (primary first, then by
// key id). primary is the account's primary key id when known ("" = unknown: with a single key it is
// treated as the primary). only restricts the result to one key id.
func RecoveryKeys(st *state.State, primary, only string) ([]RecoveryKeyInfo, error) {
	ring, err := st.Keyring()
	if err != nil {
		return nil, err
	}
	if primary == "" && len(ring) == 1 {
		for id := range ring {
			primary = id
		}
	}
	var out []RecoveryKeyInfo
	for id, mk := range ring {
		if only != "" && !strings.EqualFold(id, only) {
			continue
		}
		k, err := crypt.EncodeRecoveryKey(id, mk)
		if err != nil {
			return nil, err
		}
		out = append(out, RecoveryKeyInfo{KeyID: id, Primary: id == primary, Key: k})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Primary != out[j].Primary {
			return out[i].Primary
		}
		return out[i].KeyID < out[j].KeyID
	})
	if only != "" && len(out) == 0 {
		return nil, errors.New("this computer does not hold a key with that id")
	}
	if len(out) == 0 {
		return nil, errors.New("this computer holds no encryption key")
	}
	return out, nil
}
