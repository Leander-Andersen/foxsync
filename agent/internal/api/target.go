package api

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"runtime"
	"strings"
	"sync/atomic"
	"time"
)

// What this program tells the server about itself, and what the server answers (DESIGN section 49).

var agentUA atomic.Value // string

var uaVersionRE = regexp.MustCompile(`[^0-9A-Za-z.+-]`)

// SetAgentVersion sets the user-agent every request carries: foxsync-agent/<version> (<os>; <arch>).
func SetAgentVersion(version string) {
	v := uaVersionRE.ReplaceAllString(version, "")
	if v == "" {
		v = "0"
	}
	agentUA.Store(fmt.Sprintf("foxsync-agent/%s (%s; %s)", v, runtime.GOOS, runtime.GOARCH))
}

// UserAgent is the current user-agent string ("foxsync-agent/0" until SetAgentVersion ran).
func UserAgent() string {
	if s, ok := agentUA.Load().(string); ok {
		return s
	}
	return "foxsync-agent/0"
}

// ChannelNote is the update channel the server last announced for this computer (DESIGN section 49.7): the channel
// name (main | beta) and who decided it (server | account: the administrator set it for this account).
type ChannelNote struct {
	Name   string
	Source string
}

var seenChannel atomic.Pointer[ChannelNote]

func validChannelName(c string) bool { return c == "main" || c == "beta" }

// SetSeenChannel remembers a channel learned elsewhere (the state file of the last update check, at start-up).
func SetSeenChannel(name, source string) {
	if !validChannelName(name) {
		return
	}
	if source != "account" {
		source = "server"
	}
	seenChannel.Store(&ChannelNote{Name: name, Source: source})
}

// SeenChannel is the channel the most recent device answer announced (zero value: none yet, or an old server).
func SeenChannel() ChannelNote {
	if c := seenChannel.Load(); c != nil {
		return *c
	}
	return ChannelNote{}
}

// SetClientHeaders adds what every request to the server carries: the user-agent (with the version) and, once the
// server has announced it, the update channel. The computer never chooses the channel: the header only lets the
// unauthenticated manifest fetch serve the version the authenticated answers announced. Without it the server
// serves its own channel.
func SetClientHeaders(req *http.Request) {
	req.Header.Set("user-agent", UserAgent())
	if c := seenChannel.Load(); c != nil {
		req.Header.Set("x-foxsync-channel", c.Name)
	}
}

// Target is the version the administrator wants the computers to run, as the server last said it.
type Target struct {
	Version  string
	Rollback bool // an explicit roll back: older than the installed version is allowed (down to the signed floor)
	Locked   bool // the administrator locked every computer to this version (x-foxsync-locked), rather than the channel choosing it
	SeenAt   time.Time
}

var targetRE = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]{1,32})?$`)

// ParseTarget reads x-foxsync-target / x-foxsync-rollback; ok is false when the server sent no valid target.
func ParseTarget(h http.Header) (Target, bool) {
	v := h.Get("x-foxsync-target")
	if !targetRE.MatchString(v) {
		return Target{}, false
	}
	return Target{Version: v, Rollback: h.Get("x-foxsync-rollback") == "1", Locked: h.Get("x-foxsync-locked") == "1", SeenAt: time.Now()}, true
}

var seenTarget atomic.Pointer[Target]

func noteTarget(h http.Header) {
	if c := strings.ToLower(strings.TrimSpace(h.Get("x-foxsync-channel"))); validChannelName(c) {
		SetSeenChannel(c, strings.ToLower(strings.TrimSpace(h.Get("x-foxsync-channel-source"))))
	}
	if t, ok := ParseTarget(h); ok {
		seenTarget.Store(&t)
	}
}

// SeenTarget is the target announced by the most recent server response in this process (nil: none yet, or an old server).
func SeenTarget() *Target { return seenTarget.Load() }

// NoteTarget records a target learned elsewhere (the update check reads it from the manifest response).
func NoteTarget(h http.Header) { noteTarget(h) }

var (
	serverDate atomic.Int64 // the Date header of the last answer, unix seconds
	serverSeen atomic.Int64 // when this computer got it, unix nanoseconds
)

// noteDate remembers the server's clock from an answer's Date header.
func noteDate(h http.Header) {
	if t, err := http.ParseTime(h.Get("Date")); err == nil {
		serverDate.Store(t.Unix())
		serverSeen.Store(time.Now().UnixNano())
	}
}

// ServerNow is the server's clock now (the last Date header plus the time since), 0 when no answer had one yet or
// it is old. The merge uses it to bound this computer's own change times.
func ServerNow() int64 {
	d, seen := serverDate.Load(), serverSeen.Load()
	if d == 0 || time.Since(time.Unix(0, seen)) > 10*time.Minute {
		return 0
	}
	return d + int64(time.Since(time.Unix(0, seen))/time.Second)
}

// ---- the administrator's side (devices of an administrator's account only) ----

// AvailableRelease is a version an administrator may choose.
type AvailableRelease struct {
	Version     string `json:"version"`
	Plain       bool   `json:"plain"`
	MinVersion  string `json:"min_version"`
	PublishedAt string `json:"published_at"`
}

// TargetOverview is GET /api/admin/update-target.
type TargetOverview struct {
	Target struct {
		Version  string `json:"version"`
		Rollback bool   `json:"rollback"`
		Source   string `json:"source"` // "set" (the lock) or "default" (the channels)
		Stale    bool   `json:"stale"`
	} `json:"target"`
	// Channels are the versions the two channels resolve to now; Stored is the lock (nil: none).
	Channels struct {
		Main string `json:"main"`
		Beta string `json:"beta"`
	} `json:"channels"`
	Stored *struct {
		Version  string `json:"version"`
		Rollback bool   `json:"rollback"`
	} `json:"stored"`
	// ServerChannel is the channel every computer follows unless an administrator set one for its account.
	ServerChannel  string             `json:"server_channel"`
	DefaultVersion string             `json:"default_version"`
	Available      []AvailableRelease `json:"available"`
	DevicesByVer   []struct {
		Version *string `json:"version"`
		Count   int     `json:"count"`
	} `json:"devices_by_version"`
}

func (c *Client) UpdateTarget(ctx context.Context) (*TargetOverview, error) {
	var out TargetOverview
	if _, err := c.jsonCall(ctx, "GET", "/api/admin/update-target", nil, &out, 200); err != nil {
		return nil, err
	}
	return &out, nil
}

// SetUpdateTarget makes version the one every computer runs; rollback marks it as an explicit roll back.
func (c *Client) SetUpdateTarget(ctx context.Context, version string, rollback bool) error {
	_, err := c.jsonCall(ctx, "PUT", "/api/admin/update-target", map[string]any{"version": version, "rollback": rollback}, nil, 200)
	return err
}

// ClearUpdateTarget goes back to the default (the newest plain release).
func (c *Client) ClearUpdateTarget(ctx context.Context) error {
	_, err := c.jsonCall(ctx, "DELETE", "/api/admin/update-target", nil, nil, 200)
	return err
}

// ResetSeenTarget is for tests.
func ResetSeenTarget() { seenTarget.Store(nil); seenChannel.Store(nil) }

// SetServerChannel sets the channel every computer follows (main or beta); an administrator's device only.
func (c *Client) SetServerChannel(ctx context.Context, channel string) error {
	_, err := c.jsonCall(ctx, "PUT", "/api/admin/update-channel", map[string]any{"channel": channel}, nil, 200)
	return err
}
