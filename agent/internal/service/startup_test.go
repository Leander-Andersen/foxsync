package service

import (
	"os"
	"strings"
	"testing"
)

type fakeRun struct {
	values map[string]string
	off    map[string]bool
}

// windowsStartup plays Windows with a registry of its own.
func windowsStartup(t *testing.T) *fakeRun {
	t.Helper()
	f := &fakeRun{map[string]string{}, map[string]bool{}}
	g, r, w, d := goos, readStartup, writeStartup, deleteStartup
	t.Cleanup(func() { goos, readStartup, writeStartup, deleteStartup = g, r, w, d })
	goos = "windows"
	readStartup = func(n string) (string, bool, error) { return f.values[n], f.off[n], nil }
	writeStartup = func(n, c string) error { f.values[n] = c; return nil }
	deleteStartup = func(n string) error { delete(f.values, n); return nil }
	return f
}

// Nothing is registered without the person's yes, and what they switched off stays off.
func TestStartingAtSignInIsTheAnswerOfThePerson(t *testing.T) {
	f := windowsStartup(t)
	st, _ := ensureFixture(t, true)
	if _, err := Ensure(st, testExe, nil); err != nil {
		t.Fatal(err)
	}
	if len(f.values) != 0 || InstalledMethod(st.Env) != "" || !Unwanted(st.Env) {
		t.Fatalf("registered without being asked: %v %q", f.values, InstalledMethod(st.Env))
	}
	if err := SetSignIn(st.Env, testExe, true); err != nil {
		t.Fatal(err)
	}
	if v := f.values["foxsync"]; !strings.HasSuffix(v, `" tray`) || InstalledMethod(st.Env) != Startup || Unwanted(st.Env) {
		t.Fatalf("%v %q", f.values, InstalledMethod(st.Env))
	}
	if on, off := AutostartState(st.Env, "windows", nil); on != Startup || off != "" {
		t.Fatalf("%q %q", on, off)
	}
	f.off["foxsync"] = true // switched off in Task Manager
	if on, off := AutostartState(st.Env, "windows", nil); on != "" || !strings.Contains(off, "switched off") || !Unwanted(st.Env) {
		t.Fatalf("%q %q", on, off)
	}
	delete(f.values, "foxsync")
	f.off["foxsync"] = false
	if _, err := Ensure(st, testExe, nil); err != nil || len(f.values) != 0 {
		t.Fatalf("the background sync put an entry back: %v %v", f.values, err)
	}
	if err := SetSignIn(st.Env, testExe, false); err != nil {
		t.Fatal(err)
	}
	if len(f.values) != 0 || !Unwanted(st.Env) || !SignInState(st.Env).Asked {
		t.Fatalf("%v %+v", f.values, SignInState(st.Env))
	}
}

// An older install keeps its task until the person asks for something; then the entry is there before the task goes.
func TestAnOlderInstallMovesOnlyWhenAsked(t *testing.T) {
	f := windowsStartup(t)
	st, _ := ensureFixture(t, true)
	f.values["foxsync tray"] = `"old" tray`
	if err := os.MkdirAll(st.Env.DataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(taskMarkerPath(st.Env), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if InstalledMethod(st.Env) != Task || Unwanted(st.Env) || f.values["foxsync"] != "" {
		t.Fatalf("%q %v", InstalledMethod(st.Env), f.values)
	}
	writeStartup = func(string, string) error { return nil } // the entry does not arrive
	if _, err := MoveFromTask(st.Env, testExe); err == nil || !fileExists(taskMarkerPath(st.Env)) || f.values["foxsync tray"] == "" {
		t.Fatalf("the old way was removed before the new one was there: %v", err)
	}
	writeStartup = func(n, c string) error { f.values[n] = c; return nil }
	moved, err := MoveFromTask(st.Env, testExe)
	if err != nil || !moved || InstalledMethod(st.Env) != Startup {
		t.Fatalf("%v %v %q", moved, err, InstalledMethod(st.Env))
	}
	if _, there := f.values["foxsync tray"]; there || f.values["foxsync"] == "" {
		t.Fatalf("%v", f.values)
	}
}
