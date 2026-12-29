package report

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/fsutil"
	"foxsync/internal/state"
)

var (
	// ErrNotConnected: there is no server to send to.
	ErrNotConnected = errors.New("this computer is not connected to a server")
	// ErrServerOld: the server has no place for reports.
	ErrServerOld = errors.New("the server is too old to take reports")
)

// Send hands the bytes to the server as this computer and returns the number to quote.
func Send(ctx context.Context, st *state.State, body []byte) (string, error) {
	c, err := client(st)
	if err != nil {
		return "", err
	}
	n, err := c.SendReport(ctx, body)
	var ae *api.APIError
	if errors.As(err, &ae) && ae.Status == 404 {
		return "", ErrServerOld
	}
	return n, err
}

// client is the server as this computer: it needs no encryption key, a report is not encrypted.
func client(st *state.State) (*api.Client, error) {
	cfg, err := st.LoadConfig()
	if err != nil {
		return nil, err
	}
	if cfg.Server == "" || cfg.DeviceID == "" {
		return nil, ErrNotConnected
	}
	base, err := api.ParseServer(cfg.Server)
	if err != nil {
		return nil, err
	}
	return api.New(base, st.RefreshStoreFor(cfg.Server)), nil
}

// Mine is the account's reports and where they stand.
func Mine(ctx context.Context, st *state.State) ([]api.ReportRow, error) {
	c, err := client(st)
	if err != nil {
		return nil, err
	}
	return c.OwnReports(ctx)
}

// FileName is the name a saved report gets.
func FileName(t time.Time) string { return "foxsync-report-" + t.Format("20060102-150405") + ".json" }

func pendingPath(st *state.State) string {
	return filepath.Join(st.Env.DataDir, "report-pending.json")
}

// Keep holds one report back to be sent later; a newer one takes its place.
func Keep(st *state.State, body []byte) error {
	if err := fsutil.MkdirPrivate(st.Env.DataDir); err != nil {
		return err
	}
	return os.WriteFile(pendingPath(st), body, 0o600)
}

// Kept is the report held back, nil when there is none.
func Kept(st *state.State) []byte {
	b, err := os.ReadFile(pendingPath(st))
	if err != nil || len(b) > MaxBytes {
		return nil
	}
	return b
}

// Drop forgets the report held back.
func Drop(st *state.State) { _ = os.Remove(pendingPath(st)) }
