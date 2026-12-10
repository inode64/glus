package lostfiles

import "testing"

// TestTmpfilesLinesExpandTheSpecifiersOfSystemDirectories holds parseTmpfilesLine to the values that
// systemd-tmpfiles --system gives the specifiers of system directories. A specifier that depends on the machine, such
// as %m, a lone % at the end, a quoted path and a line that creates nothing give no path.
func TestTmpfilesLinesExpandTheSpecifiersOfSystemDirectories(t *testing.T) {
	t.Parallel()

	for line, want := range map[string]string{
		"d %C/foo":               "/var/cache/foo",
		"d %E/foo":               "/etc/foo",
		"d %L/foo 0755 - - -":    "/var/log/foo",
		"d %S/foo":               "/var/lib/foo",
		"d %T/foo":               "/tmp/foo",
		"d %V/foo":               "/var/tmp/foo",
		"D! %t/foo/":             "/run/foo",
		"d /var/lib/100%%":       "/var/lib/100%",
		"d %S/../log/foo":        "/var/log/foo",
		"d /var/lib/%m":          "",
		"d /var/lib/foo%":        "",
		"d %h/foo":               "",
		`d "/var/lib/foo bar"`:   "",
		"d foo":                  "",
		"z /var/lib/foo":         "",
		"# d /var/lib/foo":       "",
		"d":                      "",
		"L+ %E/foo - - - - %S/x": "/etc/foo",
	} {
		_, got, ok := parseTmpfilesLine(line)
		if got != want || ok != (want != "") {
			t.Errorf("%q: %q, %t; want %q", line, got, ok, want)
		}
	}
}
