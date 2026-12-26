//go:build !windows

package doctor

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The field scripts against a made-up computer: a fake foxsync, fake system tools and an empty home folder, so nothing
// of the computer running the tests is looked at or touched. FOXSYNC_TEST_SCRIPTS points at another copy of the scripts.
type fieldRig struct {
	t                 *testing.T
	dir, bin, home    string
	report, scriptDir string
}

func newFieldRig(t *testing.T) *fieldRig {
	t.Helper()
	d := t.TempDir()
	f := &fieldRig{t: t, dir: d, bin: filepath.Join(d, "bin"), home: filepath.Join(d, "home", "Bjørn"), report: filepath.Join(d, "report.txt")}
	f.scriptDir = os.Getenv("FOXSYNC_TEST_SCRIPTS")
	if f.scriptDir == "" {
		f.scriptDir, _ = filepath.Abs("../../scripts")
	}
	for _, p := range []string{f.bin, f.home} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	f.tool("crontab", "exit 1")
	f.tool("systemctl", "exit 1")
	return f
}

func (f *fieldRig) tool(name, body string) {
	f.t.Helper()
	p := filepath.Join(f.bin, name)
	write(f.t, p, "#!/bin/sh\n"+body+"\n")
	if err := os.Chmod(p, 0o700); err != nil {
		f.t.Fatal(err)
	}
}

// foxsync installs a fake whose doctor command runs body. Each doctor run is counted.
func (f *fieldRig) foxsync(body string) {
	f.tool("foxsync", `case "$1" in version) echo "foxsync 0.11.0 (commit x)"; exit 0 ;; esac
echo run >> "`+f.dir+`/runs"
`+body)
}

// answers makes the fake doctor print a report like the real one.
func (f *fieldRig) answers(exit int, results ...Result) {
	f.t.Helper()
	rs := []*Result{}
	for i := range results {
		if results[i].Group == "" {
			results[i].Group = GInstall
		}
		rs = append(rs, &results[i])
	}
	b, err := json.MarshalIndent(&Report{SchemaVersion: 1, Results: rs, ExitCode: exit}, "", "  ")
	if err != nil {
		f.t.Fatal(err)
	}
	write(f.t, filepath.Join(f.dir, "answer.json"), string(b)+"\n")
	f.foxsync(`cat "` + f.dir + `/answer.json"; exit ` + itoaN(exit))
}

func (f *fieldRig) runs() int {
	b, _ := os.ReadFile(filepath.Join(f.dir, "runs"))
	return strings.Count(string(b), "run")
}

func (f *fieldRig) env() []string {
	return []string{"PATH=" + f.bin + ":/usr/bin:/bin", "HOME=" + f.home, "FOXSYNC_HOME=" + f.home, "USERPROFILE=" + f.home,
		"TEMP=" + f.dir, "TMPDIR=" + f.dir, "FOXSYNC_DOCTOR_REPORT=" + f.report, "LANG=C.UTF-8"}
}

func (f *fieldRig) sh() (string, int) {
	f.t.Helper()
	cmd := exec.Command("sh", filepath.Join(f.scriptDir, "doctor.sh"))
	cmd.Env = f.env()
	b, _ := cmd.CombinedOutput()
	return string(b), cmd.ProcessState.ExitCode()
}

// pwsh runs PowerShell code with $script set to doctor.ps1.
func (f *fieldRig) pwsh(code string) (string, int) {
	f.t.Helper()
	exe, err := exec.LookPath("pwsh")
	if err != nil {
		f.t.Skip("pwsh is not installed")
	}
	cmd := exec.Command(exe, "-NoProfile", "-NonInteractive", "-Command", "$script = '"+filepath.Join(f.scriptDir, "doctor.ps1")+"'\n"+code)
	cmd.Env = f.env()
	b, _ := cmd.CombinedOutput()
	return string(b), cmd.ProcessState.ExitCode()
}

func (f *fieldRig) reportText() string {
	f.t.Helper()
	b, err := os.ReadFile(f.report)
	if err != nil {
		f.t.Fatal(err)
	}
	return string(b)
}

func has(t *testing.T, out string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("missing %q in:\n%s", w, out)
		}
	}
}

func hasNot(t *testing.T, out string, not ...string) {
	t.Helper()
	for _, w := range not {
		if strings.Contains(out, w) {
			t.Errorf("unwanted %q in:\n%s", w, out)
		}
	}
}

var autostartPass = Result{ID: "install.autostart", Status: Pass, Message: "You removed it on purpose."}

// Finding 15: the report file is pasted, so its machine-readable part hides the home folder too.
func TestFieldReportHidesTheHomeFolder(t *testing.T) {
	t.Run("sh", func(t *testing.T) {
		f := newFieldRig(t)
		f.answers(0, Result{ID: "install.binary_path", Status: Pass, Message: "foxsync is at " + f.home + "/bin/foxsync."})
		out, _ := f.sh()
		has(t, out, "~/bin/foxsync")
		hasNot(t, f.reportText(), f.home)
		has(t, f.reportText(), "machine-readable result", `"message": "foxsync is at ~/bin/foxsync."`)
	})
	t.Run("pwsh", func(t *testing.T) {
		f := newFieldRig(t)
		win := `C:\Users\Bjørn`
		f.answers(0, Result{ID: "install.binary_path", Status: Pass, Message: "foxsync is at " + win + `\bin\foxsync.exe.`})
		f.pwsh("$env:USERPROFILE = '" + win + "'\n& $script")
		hasNot(t, f.reportText(), "Bjørn\\", `Users\\Bj`)
		has(t, f.reportText(), "machine-readable result", `~\\bin\\foxsync.exe`)
	})
}

// The readable part hides the home folder whatever the letter case of the path.
func TestFieldScriptHidesTheHomeFolderInAnyCase(t *testing.T) {
	f := newFieldRig(t)
	f.answers(0, Result{ID: "install.binary_path", Status: Pass, Message: `foxsync is at c:\users\bob\bin\foxsync.exe.`})
	out, _ := f.pwsh("$env:USERPROFILE = 'C:\\Users\\Bob'\n& $script")
	hasNot(t, f.reportText()+out, `users\bob`, `users\\bob`)
}

// Finding 16: foxsync writes UTF-8 and the console of a Norwegian Windows reads code page 850.
func TestFieldScriptReadsUTF8(t *testing.T) {
	f := newFieldRig(t)
	f.answers(0, Result{ID: "profiles.linked", Status: Pass, Subject: "Bjørn på jobb", Message: `folder C:\Users\Bjørn\x`})
	out, _ := f.pwsh(`$env:USERPROFILE = 'C:\Users\Bjørn'
[Console]::OutputEncoding = [System.Text.Encoding]::GetEncoding(850)
$null = & { & $script } 6>&1 | ForEach-Object { [System.IO.File]::AppendAllText('` + f.dir + `/screen', "$_` + "`n" + `") }`)
	b, _ := os.ReadFile(filepath.Join(f.dir, "screen"))
	has(t, f.reportText(), "Bjørn på jobb: folder ~\\x")
	hasNot(t, string(b)+out, "Bj├")
}

// Finding 2: stopping the script (Ctrl-C) must not kill foxsync in the middle of its sign-in.
func TestStoppingTheFieldScriptDoesNotKillFoxsync(t *testing.T) {
	f := newFieldRig(t)
	f.foxsync(`: > "` + f.dir + `/started"; sleep 6; : > "` + f.dir + `/finished"`)
	out, _ := f.pwsh(`$ps = [PowerShell]::Create()
$null = $ps.AddScript("& '$script'")
$h = $ps.BeginInvoke()
for ($i = 0; $i -lt 200 -and -not (Test-Path '` + f.dir + `/started'); $i++) { Start-Sleep -Milliseconds 100 }
Start-Sleep -Milliseconds 500
$ps.Stop()
Start-Sleep -Seconds 8`)
	if _, err := os.Stat(filepath.Join(f.dir, "started")); err != nil {
		t.Fatalf("foxsync doctor never started\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "finished")); err != nil {
		t.Fatalf("foxsync doctor was killed\n%s", out)
	}
}

// Finding 17: one run only, and a crash is not "too old".
func TestFieldScriptsRunDoctorOnce(t *testing.T) {
	for name, c := range map[string]struct{ body, want, not string }{
		"crash":   {`echo "panic: boom" >&2; exit 2`, "stopped without a result", "too old"},
		"too old": {`echo 'foxsync: unknown command "doctor"' >&2; exit 2`, "too old to know", "without a result"},
	} {
		for _, sh := range []string{"sh", "pwsh"} {
			t.Run(name+" "+sh, func(t *testing.T) {
				f := newFieldRig(t)
				f.foxsync(c.body)
				var out string
				var code int
				if sh == "sh" {
					out, code = f.sh()
				} else {
					out, code = f.pwsh("& $script; exit $LASTEXITCODE")
				}
				has(t, out, c.want)
				hasNot(t, out, c.not)
				if code != 2 || f.runs() != 1 {
					t.Errorf("exit %d, %d runs of foxsync doctor", code, f.runs())
				}
			})
		}
	}
}

// Finding 17: another user's background sync is not this user's.
func TestFieldShellCountsOnlyThisUsersProcesses(t *testing.T) {
	f := newFieldRig(t)
	f.answers(0, autostartPass)
	mine := "  11111 foxsync /usr/bin/foxsync daemon"
	theirs := "  22222 foxsync /usr/bin/foxsync daemon"
	f.tool("ps", `case " $* " in *" -u "*) echo "`+mine+`" ;; *) echo "`+mine+`"; echo "`+theirs+`" ;; esac`)
	out, code := f.sh()
	hasNot(t, out, "22222", "more than one")
	if code != 0 {
		t.Errorf("exit %d\n%s", code, out)
	}
}

// Findings 8 and 17: what starts foxsync.
func TestFieldShellAutostart(t *testing.T) {
	t.Run("removed on purpose: foxsync doctor passes it, the script does not warn", func(t *testing.T) {
		f := newFieldRig(t)
		f.answers(0, autostartPass)
		out, code := f.sh()
		hasNot(t, out, "WARN")
		if code != 0 {
			t.Errorf("exit %d\n%s", code, out)
		}
	})
	t.Run("switched off and no doctor to ask", func(t *testing.T) {
		f := newFieldRig(t)
		f.foxsync("exit 3")
		write(t, filepath.Join(f.home, ".config", "autostart", "foxsync.desktop"), "[Desktop Entry]\nExec=foxsync daemon\nHidden=true\n")
		out, _ := f.sh()
		has(t, out, "switched off", "WARN  nothing starts foxsync")
	})
}

// A snap's browser creates folders in the home folder when it is asked for its version.
func TestFieldShellDoesNotRunSnapBrowsers(t *testing.T) {
	f := newFieldRig(t)
	f.answers(0, autostartPass)
	snap := filepath.Join(f.dir, "snap", "bin")
	write(t, filepath.Join(snap, "firefox"), "#!/bin/sh\n: > \""+f.dir+"/ran\"\n")
	_ = os.Chmod(filepath.Join(snap, "firefox"), 0o700)
	bin := f.bin
	f.bin = bin + ":" + snap
	f.sh()
	if _, err := os.Stat(filepath.Join(f.dir, "ran")); err == nil {
		t.Fatal("the snap browser was run")
	}
}

// Findings 6, 7 and 8 on Windows, with the three Windows commands the script asks made up.
func TestFieldPowerShellWindowsChecks(t *testing.T) {
	ok := []Result{{ID: "server.enrolled", Status: Pass, Message: "set up"}, {ID: "server.paused", Status: Pass, Message: "not paused"}, autostartPass}
	unsure := Result{ID: "install.background_sync", Status: Warn, Unchecked: true, Message: "cannot be told from here"}
	cim := func(exe string) string {
		if exe == "" {
			return "function global:Get-CimInstance { param($ClassName) }\n"
		}
		return "function global:Get-CimInstance { param($ClassName) [pscustomobject]@{Name='foxsyncw.exe'; CommandLine='\"" + exe + "\" daemon'; ExecutablePath='" + exe + "'; ProcessId=7; SessionId=$null} }\n"
	}
	task := func(state, exe string) string {
		return "function global:Get-ScheduledTask { param($TaskName) [pscustomobject]@{State='" + state + "'; Actions=@([pscustomobject]@{Execute='" + exe + "'; Arguments='daemon'})} }\n"
	}
	run := func(f *fieldRig, pre string) (string, int) { return f.pwsh(pre + "& $script; exit $LASTEXITCODE") }

	t.Run("no background sync", func(t *testing.T) {
		f := newFieldRig(t)
		f.answers(1, append(ok, unsure)...)
		out, code := run(f, cim("")+task("Ready", f.bin+"/foxsyncw"))
		has(t, out, "FAIL the background sync is not running")
		if code != 2 {
			t.Errorf("exit %d\n%s", code, out)
		}
	})
	t.Run("running: what foxsync could not tell is told", func(t *testing.T) {
		f := newFieldRig(t)
		f.answers(1, append(ok, unsure)...)
		out, code := run(f, cim(f.bin+"/foxsyncw")+task("Ready", f.bin+"/foxsyncw"))
		has(t, out, "PASS The background sync is running")
		hasNot(t, out, "FAIL the", "WARN")
		if code != 0 {
			t.Errorf("exit %d\n%s", code, out)
		}
	})
	t.Run("another version runs", func(t *testing.T) {
		f := newFieldRig(t)
		f.answers(0, ok...)
		old := filepath.Join(f.dir, "old")
		write(t, filepath.Join(old, "foxsync"), "#!/bin/sh\necho 'foxsync 0.9.0'\n")
		_ = os.Chmod(filepath.Join(old, "foxsync"), 0o700)
		out, code := run(f, cim(old+"/foxsyncw")+task("Ready", old+"/foxsyncw"))
		has(t, out, "runs version 0.9.0")
		if code != 2 {
			t.Errorf("exit %d\n%s", code, out)
		}
	})
	t.Run("removed on purpose", func(t *testing.T) {
		f := newFieldRig(t)
		off := Result{ID: "install.background_sync", Status: Pass, Message: "You removed the background sync on purpose."}
		f.answers(0, append(ok, off)...)
		out, code := run(f, cim(""))
		hasNot(t, out, "FAIL the", "WARN")
		if code != 0 {
			t.Errorf("exit %d\n%s", code, out)
		}
	})
	t.Run("the old task of another account", func(t *testing.T) {
		f := newFieldRig(t)
		f.answers(0, ok...)
		bobs := "function global:Get-ScheduledTask { param($TaskName) [pscustomobject]@{State='Disabled'; Principal=[pscustomobject]@{UserId='Bob'}; Actions=@()} }\n"
		out, _ := run(f, cim(f.bin+"/foxsyncw")+bobs)
		hasNot(t, out, "scheduled task \"")
	})
	t.Run("task disabled", func(t *testing.T) {
		f := newFieldRig(t)
		f.answers(0, ok...)
		out, code := run(f, cim(f.bin+"/foxsyncw")+task("Disabled", f.bin+"/foxsyncw"))
		has(t, out, `scheduled task "foxsync" is disabled`)
		if code != 1 {
			t.Errorf("exit %d\n%s", code, out)
		}
	})
}
