package clipboard

import (
	"reflect"
	"testing"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func have(names ...string) func(string) bool {
	return func(n string) bool {
		for _, x := range names {
			if x == n {
				return true
			}
		}
		return false
	}
}

func names(cs []command) []string {
	var o []string
	for _, c := range cs {
		o = append(o, c.Name)
	}
	return o
}

func TestLinuxCommandOrder(t *testing.T) {
	all := have("wl-copy", "xclip", "xsel")
	cases := []struct {
		env  map[string]string
		have func(string) bool
		want []string
	}{
		{map[string]string{"WAYLAND_DISPLAY": "wayland-0", "DISPLAY": ":0"}, all, []string{"wl-copy", "xclip", "xsel"}},
		{map[string]string{"DISPLAY": ":0"}, all, []string{"xclip", "xsel"}},
		{map[string]string{"DISPLAY": ":0"}, have("xsel"), []string{"xsel"}},
		{map[string]string{"WAYLAND_DISPLAY": "wayland-0"}, have("xclip"), nil},
		{nil, all, nil},
	}
	for i, c := range cases {
		if got := names(linuxCommands(env(c.env), c.have)); !reflect.DeepEqual(got, c.want) {
			t.Errorf("case %d: got %v want %v", i, got, c.want)
		}
	}
	got := linuxCommands(env(map[string]string{"DISPLAY": ":0"}), all)
	if !reflect.DeepEqual(got[0].Args, []string{"-selection", "clipboard"}) || !reflect.DeepEqual(got[1].Args, []string{"--clipboard", "--input"}) {
		t.Fatalf("args: %+v", got)
	}
}
