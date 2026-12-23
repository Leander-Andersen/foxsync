package tray

import (
	"testing"
)

// The menu library drops a click that nobody waits for at that moment: one made while the tray is busy must still count.
func TestClickWhileBusyIsKept(t *testing.T) {
	m := addItem("x", "")
	click := func() bool { // as systray does it
		select {
		case m.ClickedCh <- struct{}{}:
			return true
		default:
			return false
		}
	}
	if !click() {
		t.Fatal("the click is lost")
	}
	click() // a second one while the first waits is the same wish
	<-m.ClickedCh
	select {
	case <-m.ClickedCh:
		t.Fatal("clicked twice")
	default:
	}
}
