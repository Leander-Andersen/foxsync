package engine

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// An older version on B put its Shop on A's Bank by number and synced. B's person renames Shop, and B is updated before that synced.
func TestContainersRenameAfterAMergeByNumberBeforeTheUpdate(t *testing.T) {
	for _, to := range []string{"Vault", "Bank2"} {
		for _, third := range []bool{false, true} {
			t.Run(fmt.Sprint(to, third), func(t *testing.T) {
				n := 2
				if third {
					n = 3
				}
				w := newCtWorld(t, n)
				w.old(true)
				w.put(0, ffESR(5, ""))
				w.css(0, "x{}")
				w.sync(0)
				for i := 1; i < n; i++ {
					w.put(i, ffESR(5, ""))
					w.restore(i, "")
					w.sync(i)
				}
				ctAdd(w, 0, "Bank")
				w.d[0].e.plainContainers = false
				w.sync(0)
				if third {
					w.d[2].e.plainContainers = false
					w.sync(2)
					w.login(2, 6, "Bank")
				}
				time.Sleep(20 * time.Millisecond)
				ctAdd(w, 1, "Shop")
				w.sync(1)
				w.sync(0)
				time.Sleep(20 * time.Millisecond)
				w.reset(1, strings.Replace(w.list(1), `"name":"Shop"`, `"name":"`+to+`"`, 1))
				ctCookies(t, w.d[1], `UPDATE moz_cookies SET name='`+to+`', value='`+to+`'`)
				w.d[1].e.plainContainers = false
				w.sync(1)
				w.sync(0)
				if third {
					w.sync(2)
				}
				w.settled()
				ctOwn(w, "end")
			})
		}
	}
}

// The same when the other computer has deleted the second container meanwhile: this computer's one is still that one,
// never a rename of the first.
func TestContainersRenameAfterAMergeByNumberOfADeletedContainer(t *testing.T) {
	w := newCtWorld(t, 2)
	w.old(true)
	w.put(0, ffESR(5, ""))
	w.css(0, "x{}")
	w.sync(0)
	w.put(1, ffESR(5, ""))
	w.restore(1, "")
	w.sync(1)
	ctAdd(w, 0, "Bank")
	w.d[0].e.plainContainers = false
	w.sync(0)
	time.Sleep(20 * time.Millisecond)
	ctAdd(w, 1, "Shop")
	w.sync(1, 0)
	_, raw := ctRead(t, w.d[0]) // A deletes Shop
	raw["identities"] = slices.DeleteFunc(raw["identities"].([]any), func(x any) bool { return x.(map[string]any)["name"] == "Shop" })
	ctWrite(t, w.d[0], raw)
	ctCookies(t, w.d[0], `DELETE FROM moz_cookies WHERE name = 'Shop'`)
	w.sync(0)
	w.reset(1, strings.Replace(w.list(1), `"name":"Shop"`, `"name":"Vault"`, 1))
	ctCookies(t, w.d[1], `UPDATE moz_cookies SET name='Vault', value='Vault' WHERE name='Shop'`)
	w.d[1].e.plainContainers = false
	w.sync(1, 0, 1, 0)
	w.settled()
	doc, _ := ctRead(t, w.d[0])
	for _, c := range doc.Identities {
		if c.ID == 6 && c.Name != "Bank" {
			t.Errorf("A's login of Bank is under %q", c.Name)
		}
	}
	for i := range w.d { // the renamed one counts as new: the deletion of what it was before does not take it
		if l := w.list(i); !strings.Contains(l, `"name":"Vault"`) {
			t.Errorf("computer %s: %s", fzDev2Name(i), l)
		}
	}
	ctOwn(w, "end")
}

// A person calls Firefox's own container 1 "Personal" (a German Firefox says "Persönlich" there).
func TestContainersOwnNamedInEnglishKeepsTheName(t *testing.T) {
	for _, form := range []func(int, string, ...string) string{ffESR, ff162} {
		w := newCtWorld(t, 2)
		w.put(0, form(6, "", "6:Shop"))
		w.css(0, "x{}")
		w.sync(0)
		w.put(1, form(5, ""))
		w.restore(1, "")
		w.settled()
		time.Sleep(20 * time.Millisecond)
		l := strings.Replace(w.list(0), `{"l10nId":"user-context-personal","userContextId":1}`, `{"name":"Personal","userContextId":1}`, 1)
		l = strings.Replace(l, `{"userContextId":1,"l10nId":"user-context-personal"}`, `{"name":"Personal","userContextId":1}`, 1)
		l = strings.Replace(l, `{"userContextId":1}`, `{"name":"Personal","userContextId":1}`, 1)
		if !strings.Contains(l, `"Personal"`) {
			t.Fatal(l)
		}
		w.reset(0, l)
		for range 3 {
			w.sync(0, 1)
		}
		w.css(1, "z{}")
		w.sync(1, 0)
		ctAdd(w, 1, "Film")
		w.sync(1, 0)
		if !strings.Contains(w.list(0), `"Personal"`) || !strings.Contains(w.list(1), `"Personal"`) {
			t.Errorf("the name the person gave is gone: %s | %s", w.list(0), w.list(1))
		}
	}
}

// ctMergedByNumber: A is updated and has Bank at number 6; the older version on B put its Shop on that by number.
func ctMergedByNumber(t *testing.T) *ctWorld {
	w := newCtWorld(t, 2)
	w.old(true)
	w.put(0, ffESR(5, ""))
	w.css(0, "x{}")
	w.sync(0)
	w.put(1, ffESR(5, ""))
	w.restore(1, "")
	w.sync(1)
	ctAdd(w, 0, "Bank")
	w.d[0].e.plainContainers = false
	w.sync(0)
	time.Sleep(20 * time.Millisecond)
	ctAdd(w, 1, "Shop")
	w.sync(1, 0)
	w.css(0, "more{}")
	w.sync(0, 0)
	return w
}

// The version B last synced is gone from the server, so nothing shows that its number held two containers: the unknown
// name is a container of its own then, not a rename of A's Bank.
func TestContainersRenameAfterAMergeByNumberWithoutItsBase(t *testing.T) {
	w := ctMergedByNumber(t)
	time.Sleep(20 * time.Millisecond)
	w.reset(1, strings.Replace(w.list(1), `"name":"Shop"`, `"name":"Vault"`, 1))
	ctCookies(t, w.d[1], `UPDATE moz_cookies SET name='Vault', value='Vault'`)
	base, _ := w.d[1].e.St.Base(w.d[1].m.Key(), "common")
	delete(w.srv.snaps, base)
	w.d[1].e.plainContainers = false
	w.sync(1, 0)
	w.settled()
	ctOwn(w, "end")
}

// B has the second container under a number of its own too: what it calls Vault now is a third one.
func TestContainersRenameAfterAMergeByNumberBesideTheSecondOne(t *testing.T) {
	for _, pull := range []bool{false, true} {
		w := ctMergedByNumber(t)
		w.sync(1) // 6 Bank, 7 Shop on both
		w.login(0, 7, "Shop")
		ctCookies(t, w.d[1], `DELETE FROM moz_cookies`)
		w.login(1, 6, "Bank")
		w.login(1, 7, "Shop")
		time.Sleep(20 * time.Millisecond)
		w.reset(1, strings.Replace(w.list(1), `"name":"Bank"`, `"name":"Shop"`, 1))
		w.sync(1)
		if pull {
			w.sync(0)
		}
		time.Sleep(20 * time.Millisecond)
		w.reset(1, strings.Replace(w.list(1), `"name":"Shop"`, `"name":"Vault"`, 1))
		ctCookies(t, w.d[1], `UPDATE moz_cookies SET name='Vault', value='Vault' WHERE originAttributes='^userContextId=6'`)
		w.d[1].e.plainContainers = false
		w.sync(1, 0)
		w.settled()
		ctOwn(w, "end")
	}
}
