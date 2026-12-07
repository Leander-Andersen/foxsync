package snapshot

import (
	"errors"
	"regexp"
)

// Look is how a synced profile looks (DESIGN section 45): its icon and colours in the browser's profile picker
// (the Profile Groups store row: avatar, themeId, themeFg, themeBg) and the browser theme that is active in it
// (extensions.activeThemeID). It travels in the common layer, so Firefox and Waterfox copies look the same. The three
// parts are one unit: a change of any of them is one change, and two copies that disagree are one "look" conflict.
type Look struct {
	Avatar     string `json:"avatar,omitempty"`      // a standard avatar name, or the file name of a custom one
	AvatarData []byte `json:"avatar_data,omitempty"` // the custom avatar image (Profile Groups/avatars/<Avatar>)
	ThemeID    string `json:"theme_id,omitempty"`    // the active theme add-on (built in or installed)
	ThemeFg    string `json:"theme_fg,omitempty"`    // the picker's cached colours of that theme
	ThemeBg    string `json:"theme_bg,omitempty"`
	// From says which copy this look came from ("Waterfox on DESKTOP"); shown in conflicts, not part of equality.
	From string `json:"from,omitempty"`
}

// MaxAvatarData caps a custom avatar image carried in a manifest.
const MaxAvatarData = 512 << 10

var (
	avatarRE = regexp.MustCompile(`^[A-Za-z0-9._-]{1,80}$`)
	colorRE  = regexp.MustCompile(`^(rgba?\([0-9., ]{1,60}\)|#[0-9A-Fa-f]{3,8})$`)
)

// Same says whether two looks are equal (From is ignored).
func (l *Look) Same(o *Look) bool {
	if l == nil || o == nil {
		return l == nil && o == nil
	}
	return l.Avatar == o.Avatar && string(l.AvatarData) == string(o.AvatarData) && l.ThemeID == o.ThemeID &&
		l.ThemeFg == o.ThemeFg && l.ThemeBg == o.ThemeBg
}

// Copy returns an independent copy.
func (l *Look) Copy() *Look {
	if l == nil {
		return nil
	}
	c := *l
	c.AvatarData = append([]byte(nil), l.AvatarData...)
	if len(c.AvatarData) == 0 {
		c.AvatarData = nil
	}
	return &c
}

// Validate refuses values that could escape a path or are not what the picker stores.
func (l *Look) Validate() error {
	if l == nil {
		return nil
	}
	if l.Avatar != "" && (!avatarRE.MatchString(l.Avatar) || l.Avatar == "." || l.Avatar == "..") {
		return errors.New("manifest: bad avatar")
	}
	if len(l.AvatarData) > MaxAvatarData {
		return errors.New("manifest: avatar image too large")
	}
	if l.ThemeID != "" && !ValidExtID(l.ThemeID) {
		return errors.New("manifest: bad theme id")
	}
	for _, c := range []string{l.ThemeFg, l.ThemeBg} {
		if c != "" && !colorRE.MatchString(c) {
			return errors.New("manifest: bad theme colour")
		}
	}
	if len(l.From) > 200 {
		return errors.New("manifest: bad look source")
	}
	return nil
}
