// Package sanitize makes user-supplied text safe to print in human-readable CLI and terminal-UI
// output. Terminal removes C0 controls other than newline and tab, DEL, C1 controls, ANSI escape
// sequences (CSI, OSC, DCS, SOS, PM, APC and two-byte escapes) and bidi override characters, and
// replaces invalid UTF-8 with U+FFFD. Line does the same and turns newlines and tabs into spaces for
// one-line output. JSON output is not sanitised; its encoder escapes it.
package sanitize
