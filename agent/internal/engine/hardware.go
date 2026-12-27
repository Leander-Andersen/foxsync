package engine

// What this computer tells the server about its hardware, so that a computer an administrator blocked is recognised
// again (design section 99). Only hashes made with the server's salt leave it, and nothing here may stop a computer
// from connecting or syncing.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sync/atomic"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/hwid"
	"foxsync/internal/textsafe"
)

// errBlocked is what a person reads on a computer an administrator blocked.
var errBlocked = errors.New("an administrator has blocked this computer. It cannot be connected; ask your administrator")

// blockedErr adds the code the administrator finds this refusal by. It says nothing about what was recognised.
func blockedErr(code string) error {
	return fmt.Errorf("%w, and give them the code %s and the time", errBlocked, textsafe.Clean(code))
}

const (
	hardwareScanWait = 10 * time.Second // a driver that does not answer must not hold up enrolling
	hardwareEvery    = 24 * time.Hour
)

var saltRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// scanning holds while a scan runs: one that hangs cannot be stopped, and another must not be started beside it.
var scanning atomic.Bool

func readHardware(ctx context.Context, salt string) (api.Hardware, error) {
	if !scanning.CompareAndSwap(false, true) {
		return api.Hardware{}, errors.New("an earlier reading of the hardware has not ended")
	}
	done := make(chan api.Hardware, 1)
	failed := make(chan error, 1)
	go func() {
		defer scanning.Store(false)
		c, err := hwid.Scan()
		if err != nil {
			failed <- err
			return
		}
		virtual, parts := hwid.Identity(salt, c)
		done <- api.Hardware{Virtual: virtual, Parts: parts}
	}()
	select {
	case hw := <-done:
		return hw, nil
	case err := <-failed:
		return api.Hardware{}, err
	case <-time.After(hardwareScanWait):
		return api.Hardware{}, errors.New("reading the hardware took too long")
	case <-ctx.Done():
		return api.Hardware{}, ctx.Err()
	}
}

// enrollHardware sends the parts while the enrollment waits, before anybody can approve it, and tries three times.
// Errors are dropped: an enrollment without parts is a normal one, the approver is told, and the daemon sends them
// later.
func enrollHardware(ctx context.Context, client *api.Client, start *api.EnrollStart) {
	if !saltRE.MatchString(start.HWSalt) {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 2*hardwareScanWait)
	defer cancel()
	hw, err := readHardware(cctx, start.HWSalt)
	if err != nil {
		return
	}
	for try := 1; client.EnrollHardware(cctx, start.DeviceCode, hw) != nil && try < 3; try++ {
		select {
		case <-cctx.Done():
			return
		case <-time.After(time.Duration(try) * 300 * time.Millisecond):
		}
	}
}

// hardwareStamp remembers what was sent, so that it is sent again after an update and when the hardware changes, and
// looked at once a day at most.
type hardwareStamp struct {
	Device  string    `json:"device"`
	Program string    `json:"program"`
	Digest  string    `json:"digest"`
	At      time.Time `json:"at"`
}

// ReportHardware is the daemon's: program identifies the running build. Nothing is read or sent more than once a day
// for the same computer and build.
func (e *Engine) ReportHardware(ctx context.Context, program string) error {
	path := filepath.Join(e.St.Env.DataDir, "hardware-sent.json")
	var last hardwareStamp
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &last)
	}
	now := time.Now()
	same := last.Device == e.Cfg.DeviceID && last.Program == program
	if since := now.Sub(last.At); same && since >= 0 && since < hardwareEvery {
		return nil
	}
	me, err := e.API.Me(ctx)
	if err != nil {
		return err
	}
	next := hardwareStamp{Device: e.Cfg.DeviceID, Program: program, Digest: last.Digest, At: now}
	if saltRE.MatchString(me.Account.HWSalt) {
		hw, err := readHardware(ctx, me.Account.HWSalt)
		if err != nil {
			return err
		}
		b, _ := json.Marshal(hw)
		sum := sha256.Sum256(b)
		next.Digest = hex.EncodeToString(sum[:])
		if me.Device.HWMissing || !same || next.Digest != last.Digest {
			if err := e.API.SendHardware(ctx, hw); err != nil {
				return err
			}
		}
	}
	b, _ := json.Marshal(next)
	if err := os.MkdirAll(e.St.Env.DataDir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}
