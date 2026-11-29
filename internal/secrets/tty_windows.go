package secrets

import "os"

// withTerminalName does nothing on Windows: gopass and gpg there do not use
// GPG_TTY (pinentry is a window).
func withTerminalName(env []string, _ *os.File) []string { return env }
