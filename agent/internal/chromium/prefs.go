// Package chromium reads and writes the files of Chromium-family profiles (Chromium, Chrome, Brave, Vivaldi, Edge)
// that foxsync syncs: the Preferences JSON (split into single settings), the Bookmarks JSON (merged by node guid, with
// the checksum Chromium validates) and the History database (union of both sides' visits). DESIGN section 53.
package chromium

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// ParsePrefs decodes a Preferences file keeping the exact text of every number (a double such as 1.3e+16 must not turn
// into an integer on the way through).
func ParsePrefs(b []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("Preferences: %w", err)
	}
	if doc == nil {
		return nil, errors.New("Preferences: not an object")
	}
	return doc, nil
}

func escKey(k string) string {
	k = strings.ReplaceAll(k, "%", "%25")
	return strings.ReplaceAll(k, ".", "%2E")
}

func unescKey(k string) string {
	k = strings.ReplaceAll(k, "%2E", ".")
	return strings.ReplaceAll(k, "%25", "%")
}

// compact is the JSON text of a value, without HTML escaping and with sorted keys.
func compact(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "null"
	}
	return strings.TrimSuffix(buf.String(), "\n")
}

// Flatten turns a Preferences document into single settings: the dotted path of every leaf (a path element that
// contains a dot is written with %2E, a percent sign with %25) and the JSON text of its value. Arrays are leaves.
// Empty dictionaries are not settings (an absent dictionary and an empty one mean the same to the browser).
func Flatten(doc map[string]any) map[string]string {
	out := map[string]string{}
	var walk func(prefix string, v any)
	walk = func(prefix string, v any) {
		if m, ok := v.(map[string]any); ok {
			for k, x := range m {
				if prefix == "" {
					walk(escKey(k), x)
				} else {
					walk(prefix+"."+escKey(k), x)
				}
			}
			return
		}
		out[prefix] = compact(v)
	}
	walk("", doc)
	delete(out, "")
	return out
}

// SplitName splits a setting name into its path elements.
func SplitName(name string) []string {
	parts := strings.Split(name, ".")
	for i := range parts {
		parts[i] = unescKey(parts[i])
	}
	return parts
}

// setPath puts value at the path, creating dictionaries on the way (a leaf in the way is replaced).
func setPath(doc map[string]any, parts []string, value any) {
	cur := doc
	for _, p := range parts[:len(parts)-1] {
		next, ok := cur[p].(map[string]any)
		if !ok {
			next = map[string]any{}
			cur[p] = next
		}
		cur = next
	}
	cur[parts[len(parts)-1]] = value
}

// removePath deletes the leaf and the dictionaries it leaves empty.
func removePath(doc map[string]any, parts []string) {
	var rec func(m map[string]any, i int)
	rec = func(m map[string]any, i int) {
		if i == len(parts)-1 {
			delete(m, parts[i])
			return
		}
		sub, ok := m[parts[i]].(map[string]any)
		if !ok {
			return
		}
		rec(sub, i+1)
		if len(sub) == 0 {
			delete(m, parts[i])
		}
	}
	rec(doc, 0)
}

// ApplySettings changes doc: every name in remove is deleted, every name in set gets its value (JSON text). A value
// that is not valid JSON is an error and nothing is changed.
func ApplySettings(doc map[string]any, set map[string]string, remove []string) error {
	vals := map[string]any{}
	for name, txt := range set {
		dec := json.NewDecoder(strings.NewReader(txt))
		dec.UseNumber()
		var v any
		if err := dec.Decode(&v); err != nil {
			return fmt.Errorf("setting %s is not valid JSON: %w", name, err)
		}
		if m, ok := v.(map[string]any); ok && len(m) == 0 {
			continue
		}
		vals[name] = v
	}
	for _, name := range remove {
		removePath(doc, SplitName(name))
	}
	names := make([]string, 0, len(vals))
	for n := range vals {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		setPath(doc, SplitName(n), vals[n])
	}
	return nil
}

// Marshal writes a Preferences document the way the browser does: compact, keys sorted.
func Marshal(doc map[string]any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// TrackedNames lists the settings Chromium protects with a MAC (the paths under protection.macs of this very file):
// changing one without recomputing the MAC makes the browser reset it and show "settings were changed". foxsync never
// syncs them (DESIGN section 53.3).
func TrackedNames(doc map[string]any) map[string]bool {
	out := map[string]bool{}
	prot, _ := doc["protection"].(map[string]any)
	macs, _ := prot["macs"].(map[string]any)
	var walk func(prefix string, v any)
	walk = func(prefix string, v any) {
		if m, ok := v.(map[string]any); ok {
			for k, x := range m {
				p := escKey(k)
				if prefix != "" {
					p = prefix + "." + p
				}
				walk(p, x)
			}
			return
		}
		name := strings.TrimSuffix(prefix, "_encrypted_hash")
		out[name] = true
	}
	walk("", macs)
	// account_values.* mirrors the tracked names of the signed-in account's own store
	for n := range out {
		if rest, ok := strings.CutPrefix(n, "account_values."); ok {
			out[rest] = true
		}
	}
	return out
}

// Tracked says whether a setting name is, or lies below or above, a MAC-protected setting.
func Tracked(tracked map[string]bool, name string) bool {
	if tracked[name] {
		return true
	}
	for t := range tracked {
		if strings.HasPrefix(name, t+".") || strings.HasPrefix(t, name+".") {
			return true
		}
	}
	return false
}
