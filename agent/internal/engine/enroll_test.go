package engine

import "testing"

func TestDecideFirstDevice(t *testing.T) {
	cases := []struct {
		name        string
		initialised bool
		profiles    int
		flag        bool
		wantFirst   bool
		wantErr     bool
	}{
		{"fresh server", false, 0, false, true, false},
		{"fresh server, --first-device", false, 0, true, true, false},
		{"initialised account, no profiles yet: never generate a key", true, 0, false, false, false},
		{"initialised account with profiles", true, 3, false, false, false},
		{"initialised account, --first-device is refused", true, 0, true, false, true},
		{"uninitialised but profiles exist (old key lost): do not guess", false, 2, false, false, false},
		{"uninitialised, profiles exist, explicit --first-device", false, 2, true, true, false},
	}
	for _, c := range cases {
		got, err := decideFirstDevice(c.initialised, c.profiles, c.flag)
		if got != c.wantFirst || (err != nil) != c.wantErr {
			t.Errorf("%s: first=%v err=%v", c.name, got, err)
		}
	}
}
