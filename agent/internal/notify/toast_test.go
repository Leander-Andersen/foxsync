package notify

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestToastScriptEncoding(t *testing.T) {
	raw, err := base64.StdEncoding.DecodeString(toastScript())
	if err != nil || len(raw)%2 != 0 {
		t.Fatalf("not base64 of UTF-16: %v", err)
	}
	var sb strings.Builder
	for i := 0; i < len(raw); i += 2 {
		sb.WriteRune(rune(uint16(raw[i]) | uint16(raw[i+1])<<8)) // the script is ASCII
	}
	s := sb.String()
	if s != toastScriptText {
		t.Fatal("round trip differs")
	}
	// text must come from the environment, never be spliced into the script
	if !strings.Contains(s, "$env:FOXSYNC_TOAST_TITLE") || !strings.Contains(s, "SecurityElement]::Escape") {
		t.Fatal("title and body must be read from the environment and escaped")
	}
}
