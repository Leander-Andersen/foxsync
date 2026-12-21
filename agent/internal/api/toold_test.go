package api

import "testing"

func TestAgentTooOldIsNotAccountDisabled(t *testing.T) {
	err := parseErr(426, []byte(`{"error":"agent_too_old","min_version":"0.11.0-b.5"}`))
	if !IsAgentTooOld(err) {
		t.Fatal("426 agent_too_old must be IsAgentTooOld")
	}
	if IsAccountDisabled(err) {
		t.Fatal("426 agent_too_old must not be IsAccountDisabled")
	}
	if err.MinVersion != "0.11.0-b.5" {
		t.Fatalf("min version %q", err.MinVersion)
	}
	if err.Error() != AgentTooOldMessage {
		t.Fatalf("message %q", err.Error())
	}
	if IsAgentTooOld(parseErr(403, []byte(`{"error":"account_disabled"}`))) || !IsAccountDisabled(parseErr(403, []byte(`{"error":"account_disabled"}`))) {
		t.Fatal("account_disabled and agent_too_old are different answers")
	}
	if IsAgentTooOld(parseErr(426, []byte(`{"error":"other"}`))) {
		t.Fatal("only the agent_too_old code counts")
	}
	if got := parseErr(426, []byte(`{"error":"agent_too_old","min_version":"<script>"}`)).MinVersion; got != "" {
		t.Fatalf("an invalid min_version must be dropped, got %q", got)
	}
}
