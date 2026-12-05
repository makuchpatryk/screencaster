package script

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"screencaster/internal/domain/failure"
)

// Key names a `press` step may use, checked at queue time so a typo such as
// `Down` fails before any browser starts (FR-002, decision 91, BR-001).
//
// The list and the combo grammar are read from the pinned Playwright driver
// (playwright-core 1.62.1, `SCREENCASTER_PLAYWRIGHT_CORE_VERSION` in
// internal/app/setup/pins.env; usKeyboardLayout.ts and Keyboard.press in
// server/input.ts). Refresh them with a pin bump (CODE_QUALITY known debt).
//
// Combo grammar, as the driver's own split() has it:
//   - the string is cut at every `+` that follows at least one character of
//     the token being built, so `+` alone is the key "+", `Control++` is
//     Control then "+", and `Control+` or `++` end with an empty token;
//   - every token is a key: the last is pressed, the others are held down, so
//     any key may come first (`Shift` alone is a valid press);
//   - a token is a key code from the US layout (`Enter`, `ArrowDown`, `KeyA`,
//     `Digit1`, `Numpad0`, `F5`), a modifier (`Shift`, `Control`, `Alt`,
//     `Meta`, `ControlOrMeta`) or one character;
//   - names are case-sensitive (`enter` is unknown).
//
// One character is always accepted here. The driver only knows the US layout
// characters, so a letter outside it passes this check and fails at press time
// like any other step error; refusing it would reject scripts that may work.
var playwrightKeys = []string{
	"Escape", "F1", "F2", "F3", "F4", "F5", "F6", "F7", "F8", "F9", "F10", "F11", "F12",
	"Backquote", "Digit0", "Digit1", "Digit2", "Digit3", "Digit4", "Digit5", "Digit6", "Digit7", "Digit8", "Digit9",
	"Minus", "Equal", "Backslash", "Backspace", "Tab",
	"KeyA", "KeyB", "KeyC", "KeyD", "KeyE", "KeyF", "KeyG", "KeyH", "KeyI", "KeyJ", "KeyK", "KeyL", "KeyM",
	"KeyN", "KeyO", "KeyP", "KeyQ", "KeyR", "KeyS", "KeyT", "KeyU", "KeyV", "KeyW", "KeyX", "KeyY", "KeyZ",
	"BracketLeft", "BracketRight", "CapsLock", "Semicolon", "Quote", "Enter", "Comma", "Period", "Slash",
	"ShiftLeft", "ShiftRight", "ControlLeft", "ControlRight", "MetaLeft", "MetaRight", "AltLeft", "AltRight", "AltGraph",
	"Space", "ContextMenu", "PrintScreen", "ScrollLock", "Pause",
	"PageUp", "PageDown", "Insert", "Delete", "Home", "End",
	"ArrowLeft", "ArrowUp", "ArrowRight", "ArrowDown",
	"AudioVolumeMute", "AudioVolumeDown", "AudioVolumeUp", "MediaTrackNext", "MediaTrackPrevious", "MediaPlayPause",
	"NumLock", "NumpadDivide", "NumpadMultiply", "NumpadSubtract", "NumpadAdd", "NumpadDecimal", "NumpadEnter",
	"Numpad0", "Numpad1", "Numpad2", "Numpad3", "Numpad4", "Numpad5", "Numpad6", "Numpad7", "Numpad8", "Numpad9",
	"Shift", "Control", "Alt", "Meta", "ControlOrMeta",
}

// keyAliases maps the names people and LLMs reach for to the Playwright name.
// They only feed the hint of an error; a script is never auto-corrected.
var keyAliases = map[string]string{
	"Down": "ArrowDown", "Up": "ArrowUp", "Left": "ArrowLeft", "Right": "ArrowRight",
	"Esc": "Escape", "Return": "Enter", "Del": "Delete", "Ins": "Insert",
	"PgUp": "PageUp", "PgDn": "PageDown",
	"Ctrl": "Control", "Cmd": "Meta", "Command": "Meta", "Option": "Alt",
}

// keyGeneric is the message of an unknown key with no close name to suggest.
const keyGeneric = "Playwright key names are case-sensitive, e.g. Enter, ArrowDown, Control+a"

// splitKey cuts a key combo the way the Playwright driver does: a `+` only
// separates when a token is being built, so "+" and "Control++" work.
func splitKey(key string) []string {
	var tokens []string
	building := ""
	for _, r := range key {
		if r == '+' && building != "" {
			tokens = append(tokens, building)
			building = ""
			continue
		}
		building += string(r)
	}
	return append(tokens, building)
}

// keyHint returns the Playwright name an unknown token most likely means: its
// alias, else the list name that differs only in case, else "".
func keyHint(token string) string {
	for alias, name := range keyAliases {
		if strings.EqualFold(alias, token) {
			return name
		}
	}
	if i := slices.IndexFunc(playwrightKeys, func(k string) bool { return strings.EqualFold(k, token) }); i >= 0 {
		return playwrightKeys[i]
	}
	return ""
}

// keyProblem returns why key is not a valid `press` key, or "" when it is.
// The message suggests the corrected combo when every bad token has a hint.
func keyProblem(key string) string {
	tokens := splitKey(key)
	fixed := make([]string, len(tokens))
	bad, hinted := 0, 0
	for i, tok := range tokens {
		fixed[i] = tok
		if utf8.RuneCountInString(tok) == 1 || slices.Contains(playwrightKeys, tok) {
			continue
		}
		bad++
		if h := keyHint(tok); h != "" {
			fixed[i] = h
			hinted++
		}
	}
	switch {
	case bad == 0:
		return ""
	case hinted == bad:
		return fmt.Sprintf("unknown key %q: did you mean %q?", key, strings.Join(fixed, "+"))
	default:
		return fmt.Sprintf("unknown key %q: %s", key, keyGeneric)
	}
}

// pressErrors reports every `press` whose key Playwright would not know, at
// /steps/<i>/press for both the string and the object form.
func pressErrors(s Script) failure.ValidationErrors {
	var errs failure.ValidationErrors
	for i, st := range s.Steps {
		p, ok := st.Action.(Press)
		if !ok {
			continue
		}
		if msg := keyProblem(p.Key); msg != "" {
			errs = append(errs, failure.ValidationError{Pointer: fmt.Sprintf("/steps/%d/press", i), Message: msg})
		}
	}
	return errs
}
