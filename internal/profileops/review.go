package profileops

import (
	"bytes"
	"fmt"
	"io"
	"strings"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/prompt"
)

// The review of a profile written from another machine, printed by `secrets
// ref` before it refuses or accepts such a profile and by `config accept`
// before it asks: both print the same lines.

// ReportParentValues lists what in p was chosen on another machine:
// variable names (values masked), hosts entries in full and the config
// server, if any; for a source a parent set, also what accepting lets it do.
// Text from the profile goes through prompt.Printable.
func ReportParentValues(w io.Writer, p profile.Profile) {
	fmt.Fprintf(w, "envmgr: profile %q was written from another machine (by a parent of this machine, or pulled from a child with \"envmgr parent pull\"), so these values were chosen there:\n", p.Name)
	var vars, hostsOut bytes.Buffer
	_ = profile.Write(&vars, p, false, profile.SectionVars)
	_ = profile.Write(&hostsOut, p, false, profile.SectionHosts)
	writeIndented(w, "variables (values masked)", vars.String())
	writeIndented(w, "hosts entries", hostsOut.String())
	if p.Source == nil {
		fmt.Fprintln(w, "envmgr:   config server: none")
		return
	}
	src := *p.Source
	server := prompt.Printable(src.Server)
	if !p.SourceFromParent {
		fmt.Fprintf(w, "envmgr:   config server: pulls variables from %s (%s/%s) at activation\n", server, src.App, src.Env)
		return
	}
	fmt.Fprintf(w, "envmgr:   config server: pulls variables from %s (%s/%s) at activation; set by your parent\n", server, src.App, src.Env)
	fmt.Fprintf(w, "envmgr:   accepting lets its config-server source (set by your parent) fetch %s/%s from %s with your key for exactly that app/env\n", src.App, src.Env, server)
}

// ParentValuesWarning is the first line of every such review's advice: what
// a parent-chosen value can do to a secret.
func ParentValuesWarning(w io.Writer) {
	fmt.Fprintln(w, "envmgr: a variable such as a proxy (HTTPS_PROXY, HTTP_PROXY), a URL, PATH or NODE_OPTIONS, TLS trust settings (SSL_CERT_FILE, SSL_CERT_DIR), or a hosts entry, can send the secret to another machine.")
}

func writeIndented(w io.Writer, title, lines string) {
	if lines == "" {
		fmt.Fprintf(w, "envmgr:   %s: none\n", title)
		return
	}
	fmt.Fprintf(w, "envmgr:   %s:\n", title)
	for _, l := range strings.Split(strings.TrimRight(lines, "\n"), "\n") {
		fmt.Fprintf(w, "envmgr:     %s\n", prompt.Printable(l))
	}
}
