//go:build !linux && !windows

package daemon

const watcherName = "file watching"

// dirWatcher is not available on this system: the daemon polls the in-use state on its tick.
type dirWatcher struct{}

func newWatcher(chan<- struct{}) *dirWatcher { return &dirWatcher{} }
func (*dirWatcher) ok() bool                 { return false }
func (*dirWatcher) Close()                   {}
func (*dirWatcher) Watch([]string)           {}
