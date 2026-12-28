package snapshot

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"foxsync/internal/policy"
)

// Zoom and site permissions of Chromium-family profiles (design 116). Like the store items they travel in the shared
// layer as settings no browser has, one per item, so they merge one by one; they are written into Preferences by the
// code here and by nothing else. Only what the person decided for a web site: no temporary grant, no list of the
// browser's own, no usage data, nothing tied to a device or a file path.
const (
	SitePref       = "foxsync.site."
	siteZoomRead   = SitePref + "read.zoom" // the section was read by the computer that wrote the layer
	sitePermRead   = SitePref + "read.perm"
	siteZoom       = SitePref + "zoom" // the default zoom level
	siteZoomHost   = SitePref + "zoom/"
	sitePermPrefix = SitePref + "perm/" // <kind>/<pattern>
)

// sitesRead is off where the format was not measured.
var sitesRead = storeRead

// permKinds are the permissions that travel, by their names in Preferences.
var permKinds = []string{"notifications", "media_stream_camera", "media_stream_mic", "geolocation", "popups", "sound", "javascript", "cookies", "images", "automatic_downloads"}

const sitePart = `(\*|(https?://)?(\[\*\.\])?(\[[0-9a-fA-F:.]+\]|[^\s/\\,*\[\]:?#@]+)(:(\d{1,5}|\*))?)`

var (
	sitePattern = regexp.MustCompile(`^` + sitePart + `,` + sitePart + `$`)
	siteHost    = regexp.MustCompile(`^(\[[0-9a-fA-F:.]+\]|[^\s/\\,*\[\]:?#@]+)$`)
)

func validPattern(p string) bool { return len(p) <= 600 && p != "*,*" && sitePattern.MatchString(p) }

func validHost(h string) bool { return len(h) <= 300 && siteHost.MatchString(h) }

// obj walks to a dictionary; ok is false when something on the way is there and is no dictionary.
func obj(doc map[string]any, create bool, path ...string) (map[string]any, bool) {
	cur := doc
	for _, p := range path {
		v, there := cur[p]
		next, is := v.(map[string]any)
		switch {
		case there && !is:
			return nil, false
		case !there && !create:
			return nil, true
		case !there:
			next = map[string]any{}
			cur[p] = next
		}
		cur = next
	}
	return cur, true
}

func zoomLevel(v any) (string, bool) {
	if e, is := v.(map[string]any); is {
		v = e["zoom_level"]
	}
	s := fmt.Sprint(v)
	f, err := strconv.ParseFloat(s, 64)
	return s, v != nil && err == nil && f > -10 && f < 10
}

// decision is the setting of an entry the person decided on; false for anything else.
func decision(kind string, v any) (string, bool) {
	e, _ := v.(map[string]any)
	for _, temporary := range []string{"expiration", "lifetime", "session_model"} {
		if x, there := e[temporary]; there && fmt.Sprint(x) != "0" {
			return "", false
		}
	}
	s := fmt.Sprint(e["setting"])
	return s, s == "1" || s == "2" || (s == "4" && kind == "cookies") // allow, block, cookies until the browser closes
}

// ReadSites lists the zoom levels and site decisions of a parsed Preferences document.
func ReadSites(doc map[string]any) map[string]string {
	out := map[string]string{}
	def, ok1 := obj(doc, false, "partition", "default_zoom_level")
	hosts, ok2 := obj(doc, false, "partition", "per_host_zoom_levels", "x") // "x": the ordinary pages' partition
	if ok1 && ok2 {
		out[siteZoomRead] = "1"
		if v, there := def["x"]; there {
			if s, ok := zoomLevel(v); ok {
				out[siteZoom] = s
			}
		}
		for host, v := range hosts {
			if s, ok := zoomLevel(v); ok && validHost(host) {
				out[siteZoomHost+host] = s
			}
		}
	}
	all, ok := obj(doc, false, "profile", "content_settings", "exceptions")
	if !ok {
		return out
	}
	out[sitePermRead] = "1"
	for _, kind := range permKinds {
		sites, ok := obj(all, false, kind)
		if !ok {
			delete(out, sitePermRead)
			continue
		}
		for pattern, v := range sites {
			if s, ok := decision(kind, v); ok && validPattern(pattern) {
				out[sitePermPrefix+kind+"/"+pattern] = s
			}
		}
	}
	return out
}

func (s *Staged) stageSites(doc map[string]any) {
	if !sitesRead {
		return
	}
	for name, v := range ReadSites(doc) {
		s.Prefs[policy.Common][name] = v
	}
}

// IsSitePref: the name of a synced zoom or permission item.
func IsSitePref(name string) bool { return strings.HasPrefix(name, SitePref) }

// CarrySites keeps the base's items of a section this computer did not read, so that not reading is never removing.
func CarrySites(man, base *Manifest) {
	if base == nil {
		return
	}
	for _, sec := range [][]string{{siteZoomRead, siteZoom, siteZoomHost}, {sitePermRead, sitePermPrefix}} {
		if _, read := man.Prefs[sec[0]]; read {
			continue
		}
		for name, v := range base.Prefs {
			for _, p := range sec {
				if name == p || (strings.HasSuffix(p, "/") && strings.HasPrefix(name, p)) {
					if man.Prefs == nil {
						man.Prefs = map[string]any{}
					}
					man.Prefs[name] = v
				}
			}
		}
	}
}

// writeSites puts the items of the shared layer into doc and says whether anything changed. A section is touched only
// when the layer's writer read it; then this profile's decisions that the layer lacks are removed, like any synced
// setting. Entries that are not decisions, and anything of an unknown shape, stay as they are.
func writeSites(doc map[string]any, prefs map[string]any, now time.Time) bool {
	if !sitesRead {
		return false
	}
	want := map[string]string{}
	for name, v := range prefs {
		if raw, ok := v.(string); ok && IsSitePref(name) {
			want[name] = raw
		}
	}
	have := ReadSites(doc)
	stamp := strconv.FormatInt((now.Unix()+11644473600)*1000000+int64(now.Nanosecond()/1000), 10)
	changed := false
	entry := func(field, raw string) map[string]any {
		return map[string]any{field: json.Number(raw), "last_modified": stamp}
	}
	if want[siteZoomRead] != "" && have[siteZoomRead] != "" {
		if raw, ok := want[siteZoom]; !ok && have[siteZoom] != "" {
			def, _ := obj(doc, false, "partition", "default_zoom_level")
			delete(def, "x")
			changed = true
		} else if _, valid := zoomLevel(json.Number(raw)); ok && valid && have[siteZoom] != raw {
			if def, ok := obj(doc, true, "partition", "default_zoom_level"); ok {
				def["x"], changed = json.Number(raw), true
			}
		}
		for name := range have {
			if host, is := strings.CutPrefix(name, siteZoomHost); is {
				if _, keep := want[name]; !keep {
					hosts, _ := obj(doc, false, "partition", "per_host_zoom_levels", "x")
					delete(hosts, host)
					changed = true
				}
			}
		}
		for name, raw := range want {
			host, is := strings.CutPrefix(name, siteZoomHost)
			if _, valid := zoomLevel(json.Number(raw)); !is || !valid || !validHost(host) || have[name] == raw {
				continue
			}
			hosts, ok := obj(doc, true, "partition", "per_host_zoom_levels", "x")
			if !ok {
				continue
			}
			if old, there := hosts[host]; there {
				if _, known := zoomLevel(old); !known {
					continue
				}
			}
			hosts[host], changed = entry("zoom_level", raw), true
		}
	}
	if want[sitePermRead] == "" || have[sitePermRead] == "" {
		return changed
	}
	split := func(name string) (kind, pattern string, ok bool) {
		rest, is := strings.CutPrefix(name, sitePermPrefix)
		kind, pattern, _ = strings.Cut(rest, "/")
		for _, k := range permKinds {
			if is && k == kind && validPattern(pattern) {
				return kind, pattern, true
			}
		}
		return "", "", false
	}
	for name := range have {
		if kind, pattern, ok := split(name); ok {
			if _, keep := want[name]; !keep {
				sites, _ := obj(doc, false, "profile", "content_settings", "exceptions", kind)
				delete(sites, pattern)
				changed = true
			}
		}
	}
	for name, raw := range want {
		kind, pattern, ok := split(name)
		if !ok || have[name] == raw {
			continue
		}
		if _, valid := decision(kind, map[string]any{"setting": json.Number(raw)}); !valid {
			continue
		}
		sites, ok := obj(doc, true, "profile", "content_settings", "exceptions", kind)
		if !ok {
			continue
		}
		if old, there := sites[pattern]; there {
			if _, is := old.(map[string]any); !is {
				continue
			}
		}
		sites[pattern], changed = entry("setting", raw), true
	}
	return changed
}
