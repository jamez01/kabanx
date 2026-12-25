package provider

import (
	"regexp"
	"strings"
)

var (
	// OSC sequences: ESC ] ... (BEL or ST)
	reOSC = regexp.MustCompile(`\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)
	// DCS / SOS / PM / APC string sequences: ESC [P_^X] ... (BEL or ST)
	reStrSeq = regexp.MustCompile(`\x1b[P_^X][^\x07\x1b]*(?:\x07|\x1b\\)`)
	// CSI sequences (includes private modes ?, Kitty < / >, SGR colors, cursor moves)
	reCSI = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)
	// Character set designation sequences: ESC ( B, ESC ) 0, etc.
	reCharset = regexp.MustCompile(`\x1b[()*+./-][0-9A-Za-z]`)
	// Single-character ESC sequences (including DECSC/DECRC 7/8, keypad =/>, etc.)
	reEscSingle = regexp.MustCompile(`\x1b[@-Z\\-_78=>cDMEHMNZ]`)
	// Remaining C0 control characters (except \n and \t) and DEL
	reCtrl = regexp.MustCompile(`[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]`)
)

// StripANSI removes ANSI/VT100/OSC/CSI terminal escape sequences and control
// characters from s and normalizes line endings to LF.
func StripANSI(s string) string {
	if s == "" {
		return ""
	}
	out := reOSC.ReplaceAllString(s, "")
	out = reStrSeq.ReplaceAllString(out, "")
	out = reCSI.ReplaceAllString(out, "")
	out = reCharset.ReplaceAllString(out, "")
	out = reEscSingle.ReplaceAllString(out, "")
	out = strings.ReplaceAll(out, "\r\n", "\n")
	out = strings.ReplaceAll(out, "\r", "\n")
	out = reCtrl.ReplaceAllString(out, "")
	return out
}
