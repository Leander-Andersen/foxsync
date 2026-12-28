package engine

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"filippo.io/age"

	"foxsync/internal/api"
	"foxsync/internal/crypt"
	"foxsync/internal/state"
)

// promptForKey is the terminal counterpart of the GUI's Key step, used by an interactive `foxsync enroll`
// on a device that is not the account's first: paste the recovery key (read without echo) or wait for
// another computer to share the key. It is only reached when stdin is a terminal; scripted runs keep
// the plain waiting text. Nothing here is new protocol: it calls installRecovered / installFromServer.
func promptForKey(ctx context.Context, st *state.State, client *api.Client, ident *age.X25519Identity, me *api.Me, o EnrollOpts) error {
	pub := ident.Recipient().String()
	fp := crypt.Fingerprint(pub)
	lines := make(chan string)
	go func() { // one reader for the whole prompt, so a half-read line is never lost between steps
		r := bufio.NewReader(o.In)
		for {
			l, err := r.ReadString('\n')
			if l != "" || err == nil {
				select {
				case lines <- strings.TrimRight(l, "\r\n"):
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				close(lines)
				return
			}
		}
	}()
	if o.After != nil {
		*o.After = &restOfInput{lines: lines}
	}
	next := func() (string, error) {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case l, ok := <-lines:
			if !ok {
				return "", errors.New("no input: run `foxsync unlock --recovery-key -` or share the key from another computer")
			}
			return l, nil
		}
	}
	for {
		fmt.Fprintf(o.Out, "\nThis computer needs the account key.\n  [1] Paste recovery key\n  [2] Wait for another computer to share it (fingerprint %s)\nChoose 1 or 2: ", fp)
		c, err := next()
		if err != nil {
			return err
		}
		switch strings.TrimSpace(c) {
		case "1":
			done, err := askRecoveryKey(ctx, st, client, pub, o, next)
			if done || err != nil {
				return err
			}
		case "2":
			switched, err := waitForShare(ctx, st, client, ident, fp, o, lines)
			if !switched {
				return err
			}
			done, err := askRecoveryKey(ctx, st, client, pub, o, next)
			if done || err != nil {
				return err
			}
		default:
			fmt.Fprintln(o.Out, "Please type 1 or 2.")
		}
	}
}

// restOfInput hands on the lines the prompt's reader takes after the prompt is over, so that none is lost.
type restOfInput struct {
	lines <-chan string
	left  string
}

func (r *restOfInput) Read(p []byte) (int, error) {
	if r.left == "" {
		l, ok := <-r.lines
		if !ok {
			return 0, io.EOF
		}
		r.left = l + "\n"
	}
	n := copy(p, r.left)
	r.left = r.left[n:]
	return n, nil
}

// askRecoveryKey reads recovery keys until one is accepted. done is false when the user goes back (empty line).
func askRecoveryKey(ctx context.Context, st *state.State, client *api.Client, pub string, o EnrollOpts, next func() (string, error)) (done bool, err error) {
	for {
		restore := hideInput(o.In)
		fmt.Fprint(o.Out, "Recovery key (input is hidden, starts with fsrk1; empty line to go back): ")
		l, err := next()
		restore()
		fmt.Fprintln(o.Out)
		if err != nil {
			return false, err
		}
		if strings.TrimSpace(l) == "" {
			return false, nil
		}
		rk, err := parseRecovery(l)
		if err == nil {
			var me *api.Me
			if me, err = client.Me(ctx); err == nil {
				err = installRecovered(ctx, st, client, pub, me, rk, o)
			}
		}
		if err == nil {
			return true, nil
		}
		fmt.Fprintln(o.Out, FriendlyRecoveryError(err))
	}
}

// errStartedOver ends the wait at the prompt: the account has no key any more.
var errStartedOver = errors.New("the account started over with a new key")

// waitForShare polls for a key another computer shares. switched is true when the user typed 1 to enter a
// recovery key instead; otherwise the key arrived (err nil) or waiting ended (err set).
func waitForShare(ctx context.Context, st *state.State, client *api.Client, ident *age.X25519Identity, fp string, o EnrollOpts, lines <-chan string) (switched bool, err error) {
	wait := o.WaitKey
	if wait == 0 {
		wait = 10 * time.Minute
	}
	fmt.Fprintf(o.Out, "On a computer that already has the key open foxsync, Computers, Share key, and type this fingerprint: %s\n", fp)
	fmt.Fprintf(o.Out, "Waiting up to %d minutes. Type 1 and Enter to use a recovery key instead.\n", int(wait.Minutes()))
	end := time.Now().Add(wait)
	tick := time.NewTicker(keyPollEvery())
	defer tick.Stop()
	told := ""
	for time.Now().Before(end) {
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case l, ok := <-lines:
			if !ok {
				lines = nil // stdin closed: keep waiting for the share
			} else if strings.TrimSpace(l) == "1" {
				return true, nil
			} else if told != "" && strings.TrimSpace(l) != "" {
				// the owner typed the check code the sharing computer shows
				if _, err := ConfirmKeyCode(ctx, st, client, ident, l); err != nil {
					fmt.Fprintln(o.Out, err)
					fmt.Fprint(o.Out, "Check code shown on the other computer: ")
				} else if st.HasKeys() {
					fmt.Fprintln(o.Out, "Key confirmed.")
					return false, nil
				}
			}
		case <-tick.C:
			m, err := client.Me(ctx)
			if err != nil {
				if api.IsAccountDisabled(err) {
					return false, err
				}
				if api.IsRejected(err) {
					return false, errRemoved
				}
				continue
			}
			if !m.Account.HasKey { // the owner started over with a new key: this computer makes it (DESIGN section 93)
				return false, errStartedOver
			}
			if haveKey(st, m) { // confirmed with `foxsync key confirm` in another terminal
				return false, nil
			}
			if len(m.Keys) > 0 {
				n, pend, err := installFromServer(st, ident, m, o)
				if err != nil || n > 0 {
					return false, err
				}
				if k := pendingIDs(pend); len(pend) > 0 && k != told {
					told = k
					printPending(o, pend)
					fmt.Fprint(o.Out, "Check code shown on the other computer (Enter to keep waiting): ")
				}
			}
		}
	}
	return false, errors.New("this computer is connected but has no encryption key yet; share one from another computer or run: foxsync unlock --recovery-key <key>")
}
