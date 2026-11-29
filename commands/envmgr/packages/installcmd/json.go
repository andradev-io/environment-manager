package installcmd

import (
	"encoding/json"
	"io"

	ipkg "github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/install"
)

// The --json documents (version 1). stdout then carries exactly one
// document and nothing else: installers write to stderr, and so do the
// preview, the questions, the warnings and a human summary. Refusals (exit
// 2 before a plan exists) and interrupts before a plan write no document;
// the error goes to stderr.
//
// Every list is present (empty, never null). Fields are only ever added in
// version 1; a change of meaning gets a new version.

// jsonVersion is the version of both documents.
const jsonVersion = 1

// planJSON is `install --plan --json`, and with --json the new plan of an
// --expect-plan that no longer matched (expectedId set, exitCode 2).
type planJSON struct {
	Version int    `json:"version"`
	Kind    string `json:"kind"` // "plan"
	// ID is the plan id --expect-plan compares (not packages plan's id).
	ID         string `json:"id"`
	ExpectedID string `json:"expectedId,omitempty"`
	// NeedsReview: someone else's file or a --catalog index.
	NeedsReview bool `json:"needsReview"`
	// Steps are the programs a run starts, in order (elevated first).
	Steps []stepJSON `json:"steps"`
	// Items are the entries already decided without a step (present,
	// needs you, failed checks, skipped).
	Items []install.Item `json:"items"`
	// AdminRefused names entries not checked in an elevated Windows
	// terminal (see --allow-elevated).
	AdminRefused []string `json:"adminRefused"`
	Notes        []string `json:"notes"`
	Warnings     []string `json:"warnings"`
	ExitCode     int      `json:"exitCode"`
}

// stepJSON is one program of the plan.
type stepJSON struct {
	// Kind: install, sudo-validate, refresh or sudo-drop.
	Kind    string `json:"kind"`
	Name    string `json:"name,omitempty"`
	Manager string `json:"manager,omitempty"`
	ID      string `json:"id,omitempty"`
	Bucket  string `json:"bucket,omitempty"`
	// Command is the line as the preview shows it; Argv the exact program
	// and arguments (sudo included), Env the variables the driver adds.
	Command  string   `json:"command"`
	Argv     []string `json:"argv"`
	Env      []string `json:"env"`
	Elevated bool     `json:"elevated"`
	Sudo     bool     `json:"sudo"`
	Marker   string   `json:"marker,omitempty"`
	Notes    []string `json:"notes"`
}

// reportJSON is the result of a run (`install --json`), and of "no" at the
// question (declined, every entry with a step "not run", exitCode 0).
type reportJSON struct {
	Version  int    `json:"version"`
	Kind     string `json:"kind"` // "report"
	ID       string `json:"id"`
	Declined bool   `json:"declined"`
	ExitCode int    `json:"exitCode"`
	// Items follow the plan's entries (declined: decided ones first).
	Items       []install.Item `json:"items"`
	Reboot      bool           `json:"reboot"`
	Interrupted bool           `json:"interrupted"`
	NewShell    []string       `json:"newShell"`
	Warnings    []string       `json:"warnings"`
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func items(list []install.Item) []install.Item {
	if list == nil {
		return []install.Item{}
	}
	return list
}

func planDoc(p *install.Prepared, expected string, code int) planJSON {
	doc := planJSON{Version: jsonVersion, Kind: "plan", ID: p.ID(), ExpectedID: expected, NeedsReview: p.NeedsReview(),
		Steps: []stepJSON{}, Items: items(p.Items()), AdminRefused: nonNil(p.AdminRefused()),
		Notes: nonNil(p.Notes()), Warnings: nonNil(p.Warnings()), ExitCode: code}
	for _, s := range p.Steps() {
		doc.Steps = append(doc.Steps, stepJSON{
			Kind: s.Kind.String(), Name: ipkg.Safe(s.Entry.Name), Manager: string(s.Entry.Manager), ID: s.Entry.ID, Bucket: s.Entry.Bucket,
			Command: s.Line(), Argv: nonNil(s.Argv), Env: nonNil(s.Env), Elevated: s.Elevated, Sudo: s.Sudo, Marker: s.Marker, Notes: nonNil(s.Notes),
		})
	}
	return doc
}

func reportDoc(p *install.Prepared, rep install.Report, code int) reportJSON {
	return reportJSON{Version: jsonVersion, Kind: "report", ID: p.ID(), ExitCode: code, Items: items(rep.Items),
		Reboot: rep.Reboot, Interrupted: rep.Interrupted, NewShell: nonNil(rep.NewShell), Warnings: nonNil(rep.Warnings)}
}

func declinedDoc(p *install.Prepared) reportJSON {
	list := p.Items()
	for _, s := range p.Steps() {
		if s.Kind != install.StepInstall {
			continue
		}
		list = append(list, install.Item{Name: ipkg.Safe(s.Entry.Name), Outcome: install.NotRun, Manager: s.Entry.Manager,
			Reason: "you answered no; nothing was run", Command: s.Line(), Elevated: s.Elevated})
	}
	return reportJSON{Version: jsonVersion, Kind: "report", ID: p.ID(), Declined: true, ExitCode: 0, Items: items(list),
		NewShell: []string{}, Warnings: nonNil(p.Warnings())}
}

func writeJSON(w io.Writer, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	_, err = w.Write(append(data, '\n'))
	return err
}
