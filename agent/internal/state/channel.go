package state

// Update channels (DESIGN section 49.7). main = the newest plain release, beta = the newest published version of
// any kind. A computer never chooses its channel: the server has one channel for everybody, and an administrator may
// set a different one for a single account (for testing). The server announces the result on every device response
// (x-foxsync-channel, x-foxsync-channel-source); this computer only remembers it (TargetNote) and echoes it on the
// unauthenticated manifest fetch so that the manifest matches the target it was told.

// Channel names, and who decided (the source the server announces).
const (
	ChannelMain          = "main"
	ChannelBeta          = "beta"
	ChannelSourceServer  = "server"  // the server's channel
	ChannelSourceAccount = "account" // the administrator set this channel for this account
)

// ValidChannel reports whether c is a channel name.
func ValidChannel(c string) bool { return c == ChannelMain || c == ChannelBeta }

// DescribeChannel is the plain line for the status output: "beta (server)", "beta (set for this account by the
// administrator)", or, when an administrator locked every computer to a version, "locked by the administrator to
// 0.11.0-b.2". An unknown channel (no answer from the server yet) says so.
func DescribeChannel(name, source string, locked bool, lockVersion string) string {
	if locked && lockVersion != "" {
		return "locked by the administrator to " + lockVersion
	}
	if !ValidChannel(name) {
		return "not known yet (this computer follows the server)"
	}
	if source == ChannelSourceAccount {
		return name + " (set for this account by the administrator)"
	}
	return name + " (server)"
}

// ChannelText is the status line for the last recorded look at the server (nothing recorded yet: not known yet).
func (s *State) ChannelText() string {
	n := s.LoadTargetNote()
	if n == nil {
		return DescribeChannel("", "", false, "")
	}
	return DescribeChannel(n.Channel, n.ChannelSource, n.Locked, n.Target)
}
