package engine

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"foxsync/internal/policy"
	"foxsync/internal/state"
)

// ff162 is a list as Firefox 162 writes it: its own containers have neither a name nor an l10nId.
func ff162(last int, sites string, more ...string) string {
	return ffList(9, last, `{"userContextId":1},{"userContextId":2},{"userContextId":3},{"userContextId":4}`, sites, more)
}

// ffESR is the same as Firefox 161 and ESR write it.
func ffESR(last int, sites string, more ...string) string {
	return ffList(5, last, `{"userContextId":1,"l10nId":"user-context-personal"},{"userContextId":2,"l10nId":"user-context-work"},{"userContextId":3,"l10nId":"user-context-banking"},{"userContextId":4,"l10nId":"user-context-shopping"}`, sites, more)
}

func ffList(version, last int, ids, sites string, more []string) string {
	for _, m := range more {
		n, name, _ := strings.Cut(m, ":")
		ids += `,{"userContextId":` + n + `,"name":"` + name + `","tag":"` + name + `"}`
	}
	if sites != "" {
		sites = `,"siteAssociations":{"` + sites + `":{"userContextId":1}}`
	}
	return fmt.Sprintf(`{"version":%d,"lastUserContextId":%d,"identities":[%s]%s}`, version, last, ids, sites)
}

// exact: computer i lists Firefox's four and the containers of made, each once, in the form of its own Firefox.
func (w *ctWorld) exact(i int, new bool, made ...string) {
	w.t.Helper()
	doc, raw := ctRead(w.t, w.d[i])
	var names []string
	nameless := 0
	for _, x := range raw["identities"].([]any) {
		c := x.(map[string]any)
		n, _ := c["name"].(string)
		if n != "" {
			names = append(names, n)
			continue
		}
		nameless++
		_, l10n := c["l10nId"]
		if l10n == new || c["userContextId"].(float64) > 4 {
			w.t.Errorf("computer %s (162: %v): %v", fzDev2Name(i), new, c)
		}
	}
	slices.Sort(names)
	slices.Sort(made)
	if nameless != 4 || !slices.Equal(names, made) {
		w.t.Errorf("computer %s: %d of Firefox's own and %v, want %v: %s", fzDev2Name(i), nameless, names, made, w.list(i))
	}
	want := 5
	if new {
		want = 9
	}
	if doc.Version != want {
		w.t.Errorf("computer %s: version %d, was %d", fzDev2Name(i), doc.Version, want)
	}
}

// settled: syncing everything again commits nothing.
func (w *ctWorld) settled() {
	w.t.Helper()
	for range 3 {
		for i := range w.d {
			w.sync(i)
		}
	}
	n := w.srv.n
	for i := range w.d {
		w.sync(i)
		w.sync(i)
	}
	if w.srv.n != n {
		w.t.Errorf("%d commits after everything had synced", w.srv.n-n)
	}
}

func ffOf(new bool, last int, more ...string) string {
	if new {
		return ff162(last, "", more...)
	}
	return ffESR(last, "", more...)
}

func TestContainersFirefox162Join(t *testing.T) {
	for _, a := range []bool{true, false} {
		for _, b := range []bool{true, false} {
			for _, intent := range []string{state.TransferAdopt, state.TransferMerge} {
				t.Run(fmt.Sprint(a, b, intent), func(t *testing.T) {
					w := newCtWorld(t, 2)
					w.put(0, ffOf(a, 6, "6:Shop"))
					w.css(0, "x{}")
					w.sync(0)
					w.put(1, ffOf(b, 5))
					if _, err := w.d[1].e.FirstTransfer(context.Background(), w.d[1].m, intent); err != nil {
						t.Fatal(err)
					}
					w.settled()
					w.exact(0, a, "Shop")
					w.exact(1, b, "Shop")
				})
			}
		}
	}
}

func TestContainersFirefox162Update(t *testing.T) {
	for _, forms := range [][]bool{{true, true}, {false, true}, {true, true, true, true}, {true, false, true, false}, {false, true, false, true}} {
		t.Run(fmt.Sprint(forms), func(t *testing.T) {
			w := newCtWorld(t, len(forms))
			w.old(true)
			w.put(0, ffOf(forms[0], 6, "6:Shop"))
			w.css(0, "x{}")
			w.sync(0)
			for i := 1; i < len(forms); i++ {
				w.put(i, ffOf(forms[i], 5))
				w.restore(i, "")
			}
			for i := range w.d {
				w.sync(i)
			}
			// each Firefox has written its list in its own form since
			for i := range w.d {
				w.reset(i, ffOf(forms[i], 6, "6:Shop"))
			}
			w.old(false)
			w.settled()
			for i := range w.d {
				w.exact(i, forms[i], "Shop")
			}
		})
	}
}

// A computer goes from Firefox 161 to 162, then a container is made on each side.
func TestContainersFirefox162Upgrade(t *testing.T) {
	w := newCtWorld(t, 2)
	w.put(0, ffESR(6, "", "6:Shop"))
	w.css(0, "x{}")
	w.sync(0)
	w.put(1, ffESR(5, ""))
	w.restore(1, "")
	w.settled()
	doc, _ := ctRead(t, w.d[1])
	w.reset(1, ff162(int(doc.Last), "", "6:Shop"))
	n := w.srv.n
	w.sync(1, 0, 1, 0)
	if w.srv.n != n {
		t.Errorf("%d commits for a new form of the same list", w.srv.n-n)
	}
	w.put(0, strings.Replace(w.list(0), `"identities":[`, `"identities":[{"userContextId":1001,"name":"Bank","tag":"Bank"},`, 1))
	w.sync(0, 1)
	w.settled()
	w.exact(0, false, "Shop", "Bank")
	w.exact(1, true, "Shop", "Bank")
}

// The site associations are each computer's own.
func TestContainersSiteAssociationsStay(t *testing.T) {
	w := newCtWorld(t, 2)
	w.put(0, ff162(6, "a.example", "6:Shop"))
	w.css(0, "x{}")
	w.sync(0)
	w.put(1, ff162(5, "b.example"))
	w.restore(1, "")
	w.settled()
	if h := w.headList(); strings.Contains(h, "siteAssociations") {
		t.Error("synced: " + h)
	}
	n := w.srv.n
	w.put(0, strings.Replace(w.list(0), "a.example", "c.example", 1))
	w.sync(0, 1)
	if w.srv.n != n {
		t.Errorf("%d commits for a change of the sites alone", w.srv.n-n)
	}
	w.put(0, strings.Replace(w.list(0), `"Shop"`, `"Store"`, 1))
	w.sync(0, 1)
	if !strings.Contains(w.list(0), "c.example") || !strings.Contains(w.list(1), "b.example") || strings.Contains(w.list(1), ".example\":{\"userContextId\":1},\"c") {
		t.Errorf("A %s\nB %s", w.list(0), w.list(1))
	}
}

// A computer still on b.7 sends its associations and its own form of the list: nothing to answer, again and again.
func TestContainersOlderVersionsAssociations(t *testing.T) {
	w := newCtWorld(t, 2)
	w.old(true)
	w.put(0, ff162(6, "a.example", "6:Shop"))
	w.css(0, "x{}")
	w.sync(0)
	w.put(1, ff162(5, ""))
	w.restore(1, "")
	w.sync(1, 0)
	w.d[1].e.plainContainers = false
	w.put(1, ff162(6, "b.example", "6:Shop"))
	w.settled()
	w.sync(0)                                                  // b.7 takes the list, and keeps the fields it does not know
	for _, sites := range []string{"d.example", "e.example"} { // and writes it again, in its own way
		w.reset(0, strings.Replace(strings.Replace(w.list(0), `"l10nId"`, `"was"`, -1), `"identities":[`, `"siteAssociations":{"`+sites+`":{"userContextId":1}},"identities":[`, 1))
		w.sync(0)
		n := w.srv.n
		w.sync(1, 0, 1, 0, 1)
		if w.srv.n > n {
			t.Errorf("%s: %d commits answered one of the older version", sites, w.srv.n-n)
		}
		layers, _, _, err := w.d[1].e.CompareProfile(context.Background(), w.d[1].m, w.d[1].e.Keys)
		if err != nil || layers[policy.Common].Changed {
			t.Errorf("%s: its form of the list counts as a change here: %+v %v", sites, layers[policy.Common], err)
		}
	}
	if !strings.Contains(w.list(1), "b.example") || strings.Contains(w.list(1), "e.example") {
		t.Errorf("B %s", w.list(1))
	}
}

func TestContainersListCannotBeRaised(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("folder permissions")
	}
	w := newCtWorld(t, 1)
	w.put(0, ctDocOf(6, "6:Shop"))
	w.css(0, "x{}")
	d := w.d[0]
	_ = os.Chmod(d.m.Path, 0o500)
	defer os.Chmod(d.m.Path, 0o700)
	w.sync(0)
	w.css(0, "y{}") // chrome/ itself stays writable
	w.sync(0)
	if w.head() == "" {
		t.Fatal("nothing was sent")
	}
	if n := strings.Count(d.e.Err.(*bytes.Buffer).String(), "could not be written"); n != 1 {
		t.Errorf("%d warnings", n)
	}
}

func TestContainersDamagedListIsReportedOnce(t *testing.T) {
	w := ctSynced(t)
	_ = os.WriteFile(filepath.Join(w.d[1].m.Path, containersFile), []byte("<<"), 0o600)
	w.css(1, "z{}")
	w.sync(1)
	var about []string
	for _, l := range w.d[1].e.SkippedRecorded(w.d[1].m) {
		if strings.Contains(l, containersFile) {
			about = append(about, l)
		}
	}
	if len(about) != 1 {
		t.Errorf("%q", about)
	}
}

// A fresh computer on 162 that takes the synced version gets none of its own containers back that the version lacks.
func TestContainersFirefox162FreshComputerAddsNoDefaults(t *testing.T) {
	w := newCtWorld(t, 2)
	w.put(0, `{"version":9,"lastUserContextId":6,"identities":[{"userContextId":1,"name":"Privat"},{"userContextId":6,"name":"Shop"}]}`)
	w.css(0, "x{}")
	w.sync(0)
	w.put(1, ff162(5, ""))
	if _, err := w.d[1].e.FirstTransfer(context.Background(), w.d[1].m, state.TransferAdopt); err != nil {
		t.Fatal(err)
	}
	w.settled()
	for i := range w.d {
		if doc, _ := ctRead(t, w.d[i]); len(doc.Identities) != 2 {
			t.Errorf("computer %s: %s", fzDev2Name(i), w.list(i))
		}
	}
}

// A version from before wrote the newest list in its Firefox's own form, with the ids it carries along: taking it
// leaves nothing to send.
func TestContainersOtherFormIsNoChange(t *testing.T) {
	w := newCtWorld(t, 2)
	w.d[0].e.plainContainers = true
	doc := ff162(6, "a.example", "6:Shop")
	for n := 1; n <= 4; n++ {
		doc = strings.Replace(doc, fmt.Sprintf(`{"userContextId":%d}`, n),
			fmt.Sprintf(`{"userContextId":%d,"foxsyncId":"default-%d","foxsyncName":"l:%s"}`, n, n, []string{"user-context-personal", "user-context-work", "user-context-banking", "user-context-shopping"}[n-1]), 1)
	}
	doc = strings.Replace(doc, `"name":"Shop"`, `"name":"Shop","foxsyncId":"0123456789abcdef01234567","foxsyncName":"n:Shop"`, 1)
	w.put(0, doc)
	w.css(0, "x{}")
	w.sync(0)
	w.put(1, ff162(5, ""))
	w.restore(1, "")
	layers, _, _, err := w.d[1].e.CompareProfile(context.Background(), w.d[1].m, w.d[1].e.Keys)
	if err != nil || layers[policy.Common].Changed {
		t.Errorf("changed: %+v %v", layers[policy.Common], err)
	}
	n := w.srv.n
	w.sync(1, 0, 1)
	if w.srv.n != n {
		t.Errorf("%d commits", w.srv.n-n)
	}
	w.exact(1, true, "Shop")

	// and with the browser open, where the version is only folded in: still nothing to send, round after round
	w.put(0, strings.Replace(w.list(0), "a.example", "c.example", 1))
	w.sync(0)
	release := holdProfileOpen(t, w.d[1].m.Path)
	defer release()
	w.css(0, "z{}")
	w.sync(0)
	n = w.srv.n
	w.sync(1, 1, 1)
	if w.srv.n != n {
		t.Errorf("%d commits with the browser open", w.srv.n-n)
	}
}

// A list started over holds Firefox's own again where an edited container stood: that one stays as it is.
func TestContainersListStartsOverUnderAnEditedDefault(t *testing.T) {
	w := newCtWorld(t, 2)
	w.put(0, ffESR(6, "", "6:Shop"))
	w.reset(0, strings.Replace(w.list(0), `{"userContextId":4,"l10nId":"user-context-shopping"}`, `{"userContextId":4,"name":"Rad","tag":"Rad"}`, 1))
	w.css(0, "x{}")
	w.sync(0)
	w.put(1, ffESR(5, ""))
	w.restore(1, "")
	w.settled()
	w.reset(0, ffESR(5, ""))
	w.sync(0, 1, 0, 1)
	// at home under its own number it stays Firefox's own, in the person's language: no name is written for it
	if doc, _ := ctRead(t, w.d[1]); slices.ContainsFunc(doc.Identities, func(c ctEntry) bool { return c.ID == 4 && c.Name != "" }) {
		t.Errorf("computer B: %s", w.list(1))
	}
	for i := range w.d {
		if l := w.list(i); !strings.Contains(l, `"Rad"`) || !strings.Contains(l, `"Shop"`) || !strings.Contains(l, "user-context-shopping") {
			t.Errorf("computer %s: %s", fzDev2Name(i), l)
		}
	}
}

// What an updated computer merges with the list of a version from before comes out in the form of a snapshot.
func TestContainersMergeWithAnOlderVersionIsInOneForm(t *testing.T) {
	w := newCtWorld(t, 2)
	w.d[0].e.plainContainers = true
	w.put(0, ff162(6, "a.example", "6:Shop"))
	w.css(0, "x{}")
	w.sync(0)
	w.put(1, ff162(5, "b.example"))
	w.restore(1, "")
	w.settled()
	w.sync(0)
	w.reset(0, strings.Replace(strings.Replace(w.list(0), `"l10nId"`, `"was"`, -1), `"identities":[`, `"siteAssociations":{"c.example":{"userContextId":1}},"version":9,"identities":[{"userContextId":1500,"name":"Rad","tag":"Rad"},`, 1))
	w.sync(0)
	doc, raw := ctRead(t, w.d[1])
	raw["identities"] = append(raw["identities"].([]any), map[string]any{"userContextId": doc.Last + 1, "name": "Film", "tag": "Film", "public": true})
	raw["lastUserContextId"] = doc.Last + 1
	ctWrite(t, w.d[1], raw)
	w.sync(1)
	if l := w.headList(); strings.Contains(l, "siteAssociations") || !strings.Contains(l, `"version":5`) || !strings.Contains(l, "Rad") || !strings.Contains(l, "Film") {
		t.Errorf("merged: %s", l)
	}
}
