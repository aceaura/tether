// Package inputspec is the shared parser/validator/summarizer for input event
// tokens, used by both the CLI (local exit-2 fast fail) and the agent
// (validate-first whole-batch rejection). See design D5.
package inputspec

import "fmt"

// KeyDef carries the per-platform keycode for one logical key name.
type KeyDef struct {
	VK         uint16 // Windows virtual-key code
	XKeysym    string // X11 keysym name (xdotool)
	MacKeyCode uint16 // macOS virtual keycode
}

var keys = map[string]KeyDef{}

func init() {
	for i, c := range "abcdefghijklmnopqrstuvwxyz" {
		keys[string(c)] = KeyDef{VK: uint16(0x41 + i), XKeysym: string(c), MacKeyCode: macLetters[string(c)]}
	}
	for i, c := range "0123456789" {
		keys[string(c)] = KeyDef{VK: uint16(0x30 + i), XKeysym: string(c), MacKeyCode: macDigits[string(c)]}
	}
	for i := 1; i <= 12; i++ {
		keys[fmt.Sprintf("f%d", i)] = KeyDef{VK: uint16(0x6F + i), XKeysym: fmt.Sprintf("F%d", i), MacKeyCode: macF[i]}
	}
	for name, d := range map[string]KeyDef{
		"enter":        {0x0D, "Return", 36},
		"esc":          {0x1B, "Escape", 53},
		"tab":          {0x09, "Tab", 48},
		"space":        {0x20, "space", 49},
		"backspace":    {0x08, "BackSpace", 51},
		"delete":       {0x2E, "Delete", 117},
		"insert":       {0x2D, "Insert", 114},
		"home":         {0x24, "Home", 115},
		"end":          {0x23, "End", 119},
		"pageup":       {0x21, "Prior", 116},
		"pagedown":     {0x22, "Next", 121},
		"up":           {0x26, "Up", 126},
		"down":         {0x28, "Down", 125},
		"left":         {0x25, "Left", 123},
		"right":        {0x27, "Right", 124},
		"plus":         {0xBB, "plus", 24},
		"minus":        {0xBD, "minus", 27},
		"equal":        {0xBB, "equal", 24},
		"comma":        {0xBC, "comma", 43},
		"period":       {0xBE, "period", 47},
		"slash":        {0xBF, "slash", 44},
		"semicolon":    {0xBA, "semicolon", 41},
		"quote":        {0xDE, "apostrophe", 39},
		"bracketleft":  {0xDB, "bracketleft", 33},
		"bracketright": {0xDD, "bracketright", 30},
		"backslash":    {0xDC, "backslash", 42},
		"grave":        {0xC0, "grave", 50},
	} {
		keys[name] = d
	}
}

var macLetters = map[string]uint16{
	"a": 0, "s": 1, "d": 2, "f": 3, "h": 4, "g": 5, "z": 6, "x": 7, "c": 8, "v": 9,
	"b": 11, "q": 12, "w": 13, "e": 14, "r": 15, "y": 16, "t": 17, "o": 31, "u": 32,
	"i": 34, "p": 35, "l": 37, "j": 38, "k": 40, "n": 45, "m": 46,
}

var macDigits = map[string]uint16{
	"1": 18, "2": 19, "3": 20, "4": 21, "6": 22, "5": 23, "9": 25, "7": 26, "8": 28, "0": 29,
}

var macF = map[int]uint16{
	1: 122, 2: 120, 3: 99, 4: 118, 5: 96, 6: 97, 7: 98, 8: 100, 9: 101, 10: 109, 11: 103, 12: 111,
}

// mods maps modifier names; win maps to cmd on macOS (design keys table).
var mods = map[string]KeyDef{
	"ctrl":  {0x11, "Control_L", 59},
	"alt":   {0x12, "Alt_L", 58},
	"shift": {0x10, "Shift_L", 56},
	"win":   {0x5B, "Super_L", 55},
}

// LookupKey resolves a logical key name (not modifiers).
func LookupKey(name string) (KeyDef, bool) {
	d, ok := keys[name]
	return d, ok
}

// LookupMod resolves a modifier name.
func LookupMod(name string) (KeyDef, bool) {
	d, ok := mods[name]
	return d, ok
}

// IsKeyName reports whether name is a key or modifier accepted by Validate.
func IsKeyName(name string) bool {
	_, ok := keys[name]
	if !ok {
		_, ok = mods[name]
	}
	return ok
}

// ParseKeyCombo splits "ctrl+shift+esc" into mods and the final key name.
func ParseKeyCombo(s string) ([]string, string, error) {
	parts := splitPlus(s)
	if len(parts) == 0 || parts[len(parts)-1] == "" {
		return nil, "", fmt.Errorf("input_invalid: empty key combo %q", s)
	}
	key := parts[len(parts)-1]
	modsList := parts[:len(parts)-1]
	for _, m := range modsList {
		if _, ok := mods[m]; !ok {
			return nil, "", fmt.Errorf("input_invalid: unknown modifier %q", m)
		}
	}
	if !IsKeyName(key) {
		return nil, "", fmt.Errorf("input_invalid: unknown key %q", key)
	}
	return modsList, key, nil
}

func splitPlus(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '+' {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}
