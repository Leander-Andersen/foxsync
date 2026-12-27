package main

import (
	"strings"
	"testing"

	"foxsync/internal/api"
)

func TestBackupRulesInWords(t *testing.T) {
	if got := (ruleSet{Last: 10, Daily: 14}).String(); got != "10 last, 14 daily" {
		t.Fatal(got)
	}
	// every rule off keeps everything; it must never read as "nothing"
	if got := (ruleSet{}).String(); got != "every version" {
		t.Fatal(got)
	}
}

func TestBackupNamesResolveToOneOrNone(t *testing.T) {
	list := []named{{ID: "A", Name: "Work", Emails: []string{"alice@example.org"}}, {ID: "B", Name: "work"}, {ID: "C", Name: "Shop"}}
	if id, err := onlyMatch("account", "Alice@example.org", list); err != nil || id != "A" {
		t.Fatal(id, err)
	}
	if _, err := onlyMatch("account", "Work", list); err == nil || !strings.Contains(err.Error(), "use the id") {
		t.Fatal(err)
	}
	if _, err := onlyMatch("account", "Sho", list); err == nil {
		t.Fatal("a part of a name must not match")
	}
}

func TestBackupIsListedForAdministrators(t *testing.T) {
	out, err := runAdmin(t, "admin")
	if err != nil || !strings.Contains(out, "backup") {
		t.Fatal(out, err)
	}
}

func TestBackupRefusalSaysWhatGoesAndHowToSayYes(t *testing.T) {
	n := 4
	err := explainBackupErr(&api.APIError{Status: 409, Code: "would_delete", Versions: &n, Confirm: "7.4"})
	for _, want := range []string{"deletes 4 old version", "--confirm 7.4", "Nothing was changed"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatal(err)
		}
	}
	if b := confirmBody(map[string]any{}, ""); len(b) != 0 {
		t.Fatal("no code, no yes", b)
	}
	if b := confirmBody(map[string]any{}, "7.4"); b["accept_deletions"] != true || b["confirm"] != "7.4" {
		t.Fatal(b)
	}
}
