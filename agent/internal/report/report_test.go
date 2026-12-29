package report

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"foxsync/internal/state"
)

// What a person types themselves keeps its quotes; a title the program's own texts quote does not go along.
const title = "My Secret Bookmark Title"

// Everything here must never leave the computer. Each is fed in through every free text a report has.
var forbidden = []string{
	"AGE-SECRET-KEY-1QQPQYRQFQWPQ0XJZ5TNSDXM0YQ9QXQ8PSSH2R0",
	"fsrk1qpzry9x8-gf2tvdw0-s3jn54kh-ce6mua7l",
	"age1qyqszqgpqyqszqgpqyqszqgpqyqszqgpqyqszqgpqyqszqgpqy",
	"fsa_Abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG",
	"fsr_Zyxwvutsrqponmlkjihgfedcba9876543210ZYXWVUT",
	"eyJhbGciOiJSUzI1NiJ9.eyJlbWFpbCI6ImFAYi5jIn0.c2lnbmF0dXJl",
	"9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08",
	"http://127.0.0.1:40113/?session=s3cretSessionValue",
	"foxsync://connect?server=https://sync.example.org",
	"https://bank.example.com/accounts?id=17",
	"www.private-page.example.net",
	"mybank.example.com/login",
	"hunter2-is-my-password",
	"correct-horse",
	"My Secret Bookmark Title",
	"alice.person@example.org",
	"/home/alicexample",
	`C:\Users\Alicexample`,
	"alicexample",
	"QWERTYUIOPASDFGHJKLZXCVBNM123456",
	"203.0.113.77",
}

func nasty() string {
	return `err at /home/alicexample/.mozilla/firefox/abc.default-release/places.sqlite and C:\Users\Alicexample\AppData\x, user alicexample ` +
		forbidden[0] + " " + forbidden[1] + " " + forbidden[2] + " Bearer " + forbidden[3] + " refresh " + forbidden[4] + " " + forbidden[5] +
		" " + forbidden[6] + " open " + forbidden[7] + " link " + forbidden[8] + " visit " + forbidden[9] + " or " + forbidden[10] + " or " + forbidden[11] +
		" password=" + forbidden[12] + ` token: "correct-horse" bookmark "My Secret Bookmark Title" mail alice.person@example.org key QWERTYUIOPASDFGHJKLZXCVBNM123456 from 203.0.113.77`
}

func noneOf(t *testing.T, b []byte) {
	t.Helper()
	low := strings.ToLower(string(b))
	for _, f := range forbidden {
		if strings.Contains(low, strings.ToLower(f)) {
			t.Errorf("the report holds %q", f)
		}
	}
}

func TestNothingForbiddenGoesOut(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home", "alicexample")
	data := t.TempDir()
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("FOXSYNC_HOME", data)
	st, err := state.Open()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 29, 15, 0, 0, 0, time.Local)
	ts := func(d time.Duration) string { return now.Add(d).UTC().Format(time.RFC3339) }
	line := func(d time.Duration, extra string) string {
		q, _ := json.Marshal(nasty())
		return "ts=" + ts(d) + ` level=error msg="sync failed ` + strings.ReplaceAll(string(q[1:len(q)-1]), `\"`, `\"`) + `" err=` + string(q) + " secretkey=" + forbidden[12] + " path=" + forbidden[7] + " " + extra + "\n"
	}
	log := line(-2*time.Hour, "profile=too-old") + line(-10*time.Minute, "profile=Work") + "panic: " + nasty() + "\n" + line(20*time.Minute, "profile=too-new")
	if err := os.MkdirAll(filepath.Dir(st.DaemonLogPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(st.DaemonLogPath(), []byte(log), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := Build(Input{St: st, Version: "1.2.3", Words: "It broke: " + strings.ReplaceAll(nasty(), title, ""), About: nasty(), Error: &Shown{Text: nasty(), Code: nasty(), At: "now"},
		Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	noneOf(t, b)
	var r Report
	if err := json.Unmarshal(b, &r); err != nil {
		t.Fatal(err)
	}
	if len(r.Log) != 1 || !strings.Contains(r.Log[0], "profile=Work") {
		t.Errorf("the window holds the one line of its time: %q", r.Log)
	}
	for _, want := range []string{"It broke: ", "places.sqlite", "<secret>", "<address>", "<email>"} {
		if !strings.Contains(r.Words, want) && !strings.Contains(string(b), strings.ReplaceAll(strings.ReplaceAll(want, "<", `\u003c`), ">", `\u003e`)) {
			t.Errorf("cleaned, not emptied: no %q in %s", want, r.Words)
		}
	}
}

func TestNamesAreLeftOut(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("FOXSYNC_HOME", t.TempDir())
	st, err := state.Open()
	if err != nil {
		t.Fatal(err)
	}
	cfg := &state.Config{Server: "https://sync.example.org", DeviceID: "d", DeviceName: "Kitchen-PC",
		Mappings: []state.Mapping{{LogicalID: "01AAAAAAAAAAAAAAAAAAAAAAAA", LogicalName: "Tax papers", Family: "firefox", Path: filepath.Join(home, "p", "zz.taxdir")}}}
	if err := st.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	words := "Tax papers on Kitchen-PC stopped"
	with, err := Build(Input{St: st, Version: "1", Words: words})
	if err != nil {
		t.Fatal(err)
	}
	without, err := Build(Input{St: st, Version: "1", Words: words, OmitNames: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Tax papers", "Kitchen-PC", "zz.taxdir"} {
		if strings.Contains(string(without), name) {
			t.Errorf("left out, but %q is there", name)
		}
	}
	if !strings.Contains(string(with), "Tax papers") || !strings.Contains(string(with), "Kitchen-PC") {
		t.Error("names are there unless left out")
	}
}

func TestWhen(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.Local)
	for in, want := range map[string]time.Time{"now": now, "": now, "hour": now.Add(-30 * time.Minute), "09:15": now.Add(-45 * time.Minute),
		"23:00": time.Date(2026, 12, 28, 23, 0, 0, 0, time.Local)} {
		if got, err := When(in, now); err != nil || !got.Equal(want) {
			t.Errorf("When(%q) = %v %v, want %v", in, got, err, want)
		}
	}
	for _, bad := range []string{"25:00", "9", "yesterday", "10:5"} {
		if _, err := When(bad, now); err == nil {
			t.Errorf("When(%q) took it", bad)
		}
	}
}

func TestTheSizeIsCapped(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("FOXSYNC_HOME", t.TempDir())
	st, err := state.Open()
	if err != nil {
		t.Fatal(err)
	}
	var sb strings.Builder
	now := time.Now()
	for i := 0; i < 5000; i++ {
		sb.WriteString("ts=" + now.Add(-time.Minute).UTC().Format(time.RFC3339) + " level=info msg=\"synced\" profile=\"" + strings.Repeat("a b ", 40) + "\"\n")
	}
	_ = os.MkdirAll(filepath.Dir(st.DaemonLogPath()), 0o700)
	if err := os.WriteFile(st.DaemonLogPath(), []byte(sb.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := Build(Input{St: st, Version: "1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(b) > MaxBytes || !strings.Contains(string(b), "log_lines_left_out_for_size") {
		t.Errorf("%d bytes", len(b))
	}
}
