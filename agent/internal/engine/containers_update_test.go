package engine

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"foxsync/internal/state"
)

// ctMoved: 4 is an edited container in the version; A's list starts over, so A's own Shopping gets a number above 4.
func ctMoved(t *testing.T, form func(int, string, ...string) string) *ctWorld {
	w := newCtWorld(t, 2)
	w.put(0, form(6, "", "6:Shop"))
	w.reset(0, strings.Replace(strings.Replace(w.list(0), `{"userContextId":4,"l10nId":"user-context-shopping"}`, `{"userContextId":4,"name":"Rad","tag":"Rad"}`, 1), `{"userContextId":4}`, `{"userContextId":4,"name":"Rad","tag":"Rad"}`, 1))
	w.css(0, "x{}")
	w.sync(0)
	w.put(1, form(5, ""))
	w.restore(1, "")
	w.settled()
	w.reset(0, form(5, ""))
	w.sync(0, 1, 0, 1)
	return w
}

// B is on an older version and makes a container under the number a default of Firefox's own moved to.
func TestContainersOlderVersionMakesOneOverAMovedDefault(t *testing.T) {
	w := newCtWorld(t, 2)
	w.put(0, ffESR(6, "", "6:Shop"))
	w.reset(0, strings.Replace(w.list(0), `{"userContextId":4,"l10nId":"user-context-shopping"}`, `{"userContextId":4,"name":"Rad","tag":"Rad"}`, 1))
	w.css(0, "x{}")
	w.sync(0)
	w.d[1].e.plainContainers = true
	w.put(1, ffESR(5, ""))
	w.restore(1, "")
	w.sync(0, 1, 0, 1)
	b := w.list(1)
	w.reset(0, ffESR(5, "")) // A's Firefox starts its list over: 4 is Shopping again there
	w.login(0, 4, "Shopping")
	w.sync(0)
	n := "7"
	if !strings.Contains(w.headList(), `"userContextId":7`) {
		t.Fatal("other number: " + w.headList())
	}
	w.reset(1, strings.Replace(b, `"identities":[`, `"identities":[{"userContextId":`+n+`,"name":"Bank","tag":"Bank","public":true},`, 1))
	w.login(1, 7, "Bank")
	w.sync(1)
	w.sync(0)
	for id := range ctCookies(t, w.d[0], "") {
		if strings.HasSuffix(id, "=4") || strings.Contains(id, "=4 ") {
			doc, _ := ctRead(t, w.d[0])
			for _, c := range doc.Identities {
				if c.ID == 4 && c.Name == "Bank" {
					t.Errorf("A's login of Shopping is under %q", c.Name)
				}
			}
		}
	}
}

// Firefox 162 writes a list of version 5 anew without any l10nId, also above 4 (seen in 162.0.3).
func TestContainersMovedDefaultKeepsItsNameThroughAnUpgrade(t *testing.T) {
	w := ctMoved(t, ffESR)
	for i := range w.d {
		_, raw := ctRead(t, w.d[i])
		for _, x := range raw["identities"].([]any) {
			delete(x.(map[string]any), "l10nId")
		}
		raw["version"] = 9
		if i == 1 {
			ctWrite(t, w.d[1], raw)
		}
	}
	w.sync(1, 0, 1, 0, 1, 0)
	w.settled()
	for i := range w.d {
		doc, _ := ctRead(t, w.d[i])
		for _, c := range doc.Identities {
			if c.ID > 4 && c.Name == "" {
				t.Errorf("computer %s: container %d has no name, l10nId %q", fzDev2Name(i), c.ID, c.L10n)
			}
		}
	}
}

func TestContainersMovedDefaultHasANameOn162(t *testing.T) {
	w := ctMoved(t, ff162)
	for i := range w.d {
		doc, _ := ctRead(t, w.d[i])
		for _, c := range doc.Identities {
			if c.ID > 4 && c.Name == "" {
				t.Errorf("computer %s: container %d has no name, l10nId %q", fzDev2Name(i), c.ID, c.L10n)
			}
		}
	}
}

// A holds the edited container at 4; B's list (it had taken the version) starts over and sends Firefox's own Shopping.
func ctEditedStays(t *testing.T, form func(int, string, ...string) string) *ctWorld {
	w := newCtWorld(t, 2)
	w.put(0, form(6, "", "6:Shop"))
	w.reset(0, strings.Replace(strings.Replace(w.list(0), `{"userContextId":4,"l10nId":"user-context-shopping"}`, `{"userContextId":4,"name":"Rad","tag":"Rad"}`, 1), `{"userContextId":4}`, `{"userContextId":4,"name":"Rad","tag":"Rad"}`, 1))
	w.login(0, 4, "Rad")
	w.css(0, "x{}")
	w.sync(0)
	w.put(1, form(5, ""))
	w.login(1, 4, "Shopping") // in use: it is kept and sent
	if _, err := w.d[1].e.FirstTransfer(context.Background(), w.d[1].m, state.TransferMerge); err != nil {
		t.Fatal(err)
	}
	w.sync(1, 0, 1, 0)
	w.settled()
	return w
}

func ctNoBlank(t *testing.T, w *ctWorld) {
	for i := range w.d {
		doc, _ := ctRead(t, w.d[i])
		for _, c := range doc.Identities {
			if c.ID > 4 && c.Name == "" {
				t.Errorf("computer %s: container %d has no name, l10nId %q", fzDev2Name(i), c.ID, c.L10n)
			}
		}
	}
}

func TestContainersDefaultBesideAnEditedOneHasAName(t *testing.T) {
	ctNoBlank(t, ctEditedStays(t, ff162))
}

// 161 -> 162: the browser drops every l10nId of a version 5 list.
func TestContainersDefaultBesideAnEditedOneKeepsItThroughAnUpgrade(t *testing.T) {
	w := ctEditedStays(t, ffESR)
	_, raw := ctRead(t, w.d[0])
	for _, x := range raw["identities"].([]any) {
		delete(x.(map[string]any), "l10nId")
	}
	raw["version"] = 9
	ctWrite(t, w.d[0], raw)
	w.sync(0, 1, 0, 1, 0, 1)
	w.settled()
	doc, _ := ctRead(t, w.d[1])
	for _, c := range doc.Identities {
		if c.Name == "" && c.L10n == "" {
			t.Errorf("B (161/ESR) container %d lost its label", c.ID)
		}
	}
	ctNoBlank(t, w)
}

// A (new, ESR) renames Work while B (b.7 on 162) sends the same list in 162's own form; both wrote the file.
func TestContainersRenameAgainstAnOlderVersionsForm(t *testing.T) {
	for _, later := range []int{0, 1} {
		w := newCtWorld(t, 2)
		w.put(0, ffESR(6, "", "6:Shop"))
		w.css(0, "x{}")
		w.sync(0)
		w.d[1].e.plainContainers = true
		w.put(1, ffESR(5, ""))
		w.restore(1, "")
		w.sync(1, 0, 1, 0)
		ren := func() { w.reset(0, strings.Replace(w.list(0), `"l10nId":"user-context-work"`, `"name":"Job"`, 1)) }
		form := func() {
			_, raw := ctRead(t, w.d[1])
			raw["version"] = 9
			for _, x := range raw["identities"].([]any) {
				if c := x.(map[string]any); c["name"] == nil {
					delete(c, "l10nId")
				}
			}
			ctWrite(t, w.d[1], raw)
		}
		if later == 1 {
			ren()
			time.Sleep(20 * time.Millisecond)
			form()
		} else {
			form()
			time.Sleep(20 * time.Millisecond)
			ren()
		}
		w.sync(1, 0)
		_, _, man, err := w.d[0].e.LoadHeadManifest(context.Background(), w.d[0].m.LogicalID, "common", w.head())
		if err != nil {
			t.Fatal(err)
		}
		b, _ := w.d[0].e.entryContent(context.Background(), man.Files[containersFile])
		w.sync(1, 0, 1, 0)
		for i := range w.d {
			if !strings.Contains(w.list(i), `"Job"`) {
				t.Errorf("later=%d computer %s lost the rename", later, fzDev2Name(i))
			}
		}
		if strings.Contains(string(b), `"version":9`) || !strings.Contains(string(b), "user-context-banking") {
			t.Errorf("later=%d: the updated computer sent Firefox 162's form", later)
		}
	}
}

// The other computer deletes a container that has a site here.
func TestContainersSiteOfADeletedContainer(t *testing.T) {
	w := newCtWorld(t, 2)
	w.put(0, ffESR(6, "", "6:Shop"))
	w.css(0, "x{}")
	w.sync(0)
	w.put(1, ff162(5, ""))
	w.restore(1, "")
	w.settled()
	w.reset(1, strings.Replace(w.list(1), `"identities":[`, `"siteAssociations":{"shop.example":{"userContextId":6,"includeSubdomains":false}},"identities":[`, 1))
	w.sync(1, 0)
	doc, _ := ctRead(t, w.d[0])
	w.reset(0, ffESR(int(doc.Last), ""))
	w.css(0, "y{}")
	w.sync(0, 1)
	if l := w.list(1); !strings.Contains(l, "Shop") && strings.Contains(l, "shop.example") {
		t.Errorf("B: the site still opens in the deleted container: %s", l)
	}
}

// B on an older version merges its own Shop with A's Bank by number, then B is updated.
func TestContainersUpdateAfterAMergeByNumber(t *testing.T) {
	w := newCtWorld(t, 2)
	w.put(0, ffESR(6, "", "6:Home"))
	w.css(0, "x{}")
	w.sync(0)
	w.d[1].e.plainContainers = true
	w.put(1, ffESR(5, ""))
	w.restore(1, "")
	w.sync(1, 0, 1, 0)
	doc, _ := ctRead(t, w.d[0])
	n := doc.Last + 1
	w.reset(0, strings.Replace(w.list(0), `"identities":[`, fmt.Sprintf(`"identities":[{"userContextId":%d,"name":"Bank","tag":"Bank"},`, n), 1))
	w.login(0, int(n), "Bank")
	w.sync(0)
	at := 0
	for _, x := range strings.Split(w.headList(), `{`) {
		if strings.Contains(x, `"Bank"`) {
			_, _ = fmt.Sscanf(x[strings.Index(x, `"userContextId":`)+16:], "%d", &at)
		}
	}
	time.Sleep(20 * time.Millisecond)
	w.reset(1, strings.Replace(w.list(1), `"identities":[`, fmt.Sprintf(`"identities":[{"userContextId":%d,"name":"Shop","tag":"Shop"},`, at), 1))
	w.login(1, at, "Shop")
	w.sync(1)
	w.sync(0)
	w.d[1].e.plainContainers = false
	w.sync(1)
	w.sync(0, 1, 0)
	doc, _ = ctRead(t, w.d[0])
	for _, c := range doc.Identities {
		if c.ID == n && c.Name != "Bank" {
			t.Errorf("A's login of Bank is under %q", c.Name)
		}
	}
	doc, _ = ctRead(t, w.d[1])
	for _, c := range doc.Identities {
		if c.ID == int64(at) && c.Name != "Shop" {
			t.Errorf("B's login of Shop is under %q", c.Name)
		}
	}
}

// ctAdd makes a container the way Firefox does, under its next number, and logs in there.
func ctAdd(w *ctWorld, i int, name string) {
	doc, raw := ctRead(w.t, w.d[i])
	raw["identities"] = append(raw["identities"].([]any), map[string]any{"userContextId": doc.Last + 1, "name": name, "tag": name, "public": true})
	raw["lastUserContextId"] = doc.Last + 1
	ctWrite(w.t, w.d[i], raw)
	w.login(i, int(doc.Last+1), name)
}

// ctOwn checks that every computer's logins are under the container they were made in.
func ctOwn(w *ctWorld, what string) {
	w.t.Helper()
	for i := range w.d {
		doc, _ := ctRead(w.t, w.d[i])
		at := map[int64]string{}
		for _, c := range doc.Identities {
			at[c.ID] = c.Name
		}
		for row := range ctCookies(w.t, w.d[i], "") {
			var id int64
			_, _ = fmt.Sscanf(row[strings.Index(row, "=")+1:], "%d", &id)
			tag := row[strings.LastIndexAny(row, "= ")+1:]
			if at[id] != tag {
				w.t.Errorf("%s: computer %s: the login of %s (%s) is under %q: %s", what, fzDev2Name(i), tag, row, at[id], w.list(i))
			}
		}
	}
}

// Two computers on an older version each make their first container, and are updated one after the other.
func TestContainersBothMadeOneThenUpdate(t *testing.T) {
	for _, first := range []int{0, 1} {
		for _, merged := range []bool{true, false} { // the second syncs before its update, or only after
			w := newCtWorld(t, 2)
			w.old(true)
			w.put(0, ffESR(5, ""))
			w.css(0, "x{}")
			w.sync(0)
			w.put(1, ffESR(5, ""))
			w.restore(1, "")
			w.sync(1, 0)
			second := 1 - first
			ctAdd(w, first, "Bank")
			w.d[first].e.plainContainers = false
			w.sync(first)
			time.Sleep(20 * time.Millisecond)
			ctAdd(w, second, "Shop")
			if merged {
				w.sync(second, first)
			}
			w.d[second].e.plainContainers = false
			w.sync(second, first, second, first)
			w.settled()
			what := fmt.Sprintf("%d first, merged %v", first, merged)
			ctOwn(w, what)
			for i := range w.d {
				if l := w.list(i); strings.Count(l, `"name":"Bank"`) < 1 || strings.Count(l, `"name":"Shop"`) != 1 {
					t.Errorf("%s: computer %s: %s", what, fzDev2Name(i), l)
				}
			}
		}
	}
}

// A rename made on one computer before, while or after it is updated: the same container, with its data.
func TestContainersRenameAroundTheUpdate(t *testing.T) {
	for _, when := range []string{"before, synced", "before, not synced", "after"} {
		w := newCtWorld(t, 2)
		w.old(true)
		w.put(0, ffESR(5, ""))
		w.css(0, "x{}")
		ctAdd(w, 0, "Bank")
		w.sync(0)
		w.put(1, ffESR(5, ""))
		w.restore(1, "")
		w.sync(1, 0)
		w.d[0].e.plainContainers = false
		w.sync(0, 1, 0) // the older version now carries the ids along
		ren := func() {
			w.reset(1, strings.Replace(w.list(1), `"name":"Bank"`, `"name":"Vault"`, 1))
			ctCookies(t, w.d[1], `UPDATE moz_cookies SET name='Vault', value='Vault'`)
		}
		time.Sleep(20 * time.Millisecond)
		if when != "after" {
			ren()
		}
		if when == "before, synced" {
			w.sync(1)
		}
		w.d[1].e.plainContainers = false
		w.sync(1)
		if when == "after" {
			ren()
		}
		w.sync(1, 0, 1, 0)
		w.settled()
		doc, _ := ctRead(t, w.d[1])
		found := false
		for _, c := range doc.Identities {
			found = found || c.ID == 6 && c.Name == "Vault"
		}
		if !found {
			t.Errorf("%s: %s", when, w.list(1))
		}
		// an older version's rename that was synced first leaves the old name as an empty container: it cannot be told
		// from a merge by number
		if when != "before, synced" {
			for i := range w.d {
				if l := w.list(i); strings.Contains(l, `"name":"Bank"`) || strings.Count(l, `"name":"Vault"`) != 1 {
					t.Errorf("%s: computer %s: %s", when, fzDev2Name(i), l)
				}
			}
		}
	}
}
