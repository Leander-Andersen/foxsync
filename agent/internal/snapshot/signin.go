package snapshot

import (
	"encoding/json"
	"os"
	"path/filepath"

	"foxsync/internal/policy"
)

// SignInNotices says, for every installed add-on whose data foxsync does not copy (DESIGN section 61) and that has none
// in this profile, what the person has to do. It is shown once, after a profile was filled for the first time.
func SignInNotices(profileDir string) []string {
	b, err := os.ReadFile(filepath.Join(profileDir, "extensions.json"))
	if err != nil {
		return nil
	}
	var doc struct {
		Addons []struct {
			ID            string `json:"id"`
			Location      string `json:"location"`
			DefaultLocale struct {
				Name string `json:"name"`
			} `json:"defaultLocale"`
		} `json:"addons"`
	}
	if json.Unmarshal(b, &doc) != nil {
		return nil
	}
	uuids := LocalUUIDs(profileDir)
	var out []string
	for _, a := range doc.Addons {
		if a.Location != "app-profile" || !ValidExtID(a.ID) || !policy.IsPasswordManager(a.ID) {
			continue
		}
		if _, err := os.Stat(filepath.Join(profileDir, "extensions", a.ID+".xpi")); err != nil {
			continue
		}
		if ents, _ := os.ReadDir(filepath.Join(profileDir, "browser-extension-data", a.ID)); len(ents) > 0 {
			continue
		}
		if u := uuids[a.ID]; uuidRE.MatchString(u) && len(storageDirs(profileDir, u)) > 0 {
			continue
		}
		name := a.DefaultLocale.Name
		if name == "" {
			name = a.ID
		}
		if policy.IsSetUpPerComputer(a.ID) {
			out = append(out, name+": set up here, foxsync does not copy its codes or keys")
		} else {
			out = append(out, name+": sign in on this computer")
		}
	}
	return out
}
