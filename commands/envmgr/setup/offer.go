package setup

import (
	gocontext "context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/prompt"
)

// OfferFile is the marker, inside ENVMGR_HOME, that the setup wizard was
// offered on a bare `envmgr` (plan section 9). It is written once the person
// answered, yes or no, so the offer is made once.
const OfferFile = "setup-offer.json"

// offerQuestion is asked on stderr ([y/N] is added by the prompt).
const offerQuestion = "New here? Run the setup wizard?"

// offerDeps is what the offer takes from the process; tests replace it.
type offerDeps struct {
	stdin          *os.File
	stdout, stderr *os.File
	errw           io.Writer // where the question goes; nil: stderr
	isTerminal     func(*os.File) bool
	storeDir       func() (string, error)
	now            func() time.Time
	runWizard      func(ctx gocontext.Context) error
}

// OfferOnBareRun is called by a bare `envmgr` that is about to open the TUI.
// On a fresh machine (see fresh), with stdin, stdout and stderr all
// terminals, it asks once whether to run the setup wizard. ran is true when
// the wizard ran; err is then its result (nil, or an *exitcode.Error) and
// the TUI is not opened. In every other case (not a terminal, not fresh, any
// detection error, no, end of input) it returns false and the caller goes on
// as before. It never asks when stdout is captured (eval).
func OfferOnBareRun(cmd *cobra.Command) (ran bool, err error) {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = gocontext.Background()
	}
	d := offerDeps{
		stdin: os.Stdin, stdout: os.Stdout, stderr: os.Stderr,
		isTerminal: prompt.IsTerminal,
		storeDir:   profile.DefaultDir,
		now:        time.Now,
		runWizard: func(ctx gocontext.Context) error {
			req, err := parseFlags(flagValues{}, func(string) bool { return false })
			if err != nil {
				return err
			}
			return run(ctx, req, productionDeps(), os.Stdout, os.Stderr)
		},
	}
	return offer(ctx, d)
}

func offer(ctx gocontext.Context, d offerDeps) (bool, error) {
	if !d.isTerminal(d.stdin) || !d.isTerminal(d.stdout) || !d.isTerminal(d.stderr) {
		return false, nil
	}
	dir, err := d.storeDir()
	if err != nil {
		return false, nil
	}
	if ok, err := fresh(dir); err != nil || !ok {
		return false, nil
	}
	errw := d.errw
	if errw == nil {
		errw = d.stderr
	}
	p := &prompt.Prompter{In: prompt.NewReader(d.stdin), Out: errw}
	yes, err := p.Confirm(ctx, offerQuestion)
	if err != nil && !errors.Is(err, prompt.ErrQuit) {
		// End of input or a cancel is not an answer: nothing is written and
		// the offer comes again next time.
		fmt.Fprintln(errw)
		return false, nil
	}
	// q at the question is a "no".
	answer := "no"
	if yes {
		answer = "yes"
	}
	if werr := writeOfferMarker(dir, answer, d.now()); werr != nil {
		fmt.Fprintf(errw, "envmgr: could not record the answer (%v); the question may come again\n", werr)
	}
	if !yes {
		return false, nil
	}
	return true, d.runWizard(ctx)
}

// fresh is the one definition of a fresh machine for the offer: ENVMGR_HOME
// holds no profile, no dotfiles.json and no offer marker. It only reads;
// anything it cannot read is an error (no offer).
func fresh(dir string) (bool, error) {
	if dir == "" {
		return false, errors.New("no envmgr home folder")
	}
	info, err := os.Stat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return true, nil // nothing there yet
	case err != nil:
		return false, err
	case !info.IsDir():
		return false, fmt.Errorf("%s is not a folder", dir)
	}
	for _, name := range []string{"dotfiles.json", OfferFile} {
		_, err := os.Lstat(filepath.Join(dir, name))
		switch {
		case err == nil:
			return false, nil
		case !errors.Is(err, fs.ErrNotExist):
			return false, err
		}
	}
	names, err := (&profile.Store{Dir: dir}).List()
	if err != nil {
		return false, err
	}
	return len(names) == 0, nil
}

type offerMarker struct {
	Asked  time.Time `json:"asked"`
	Answer string    `json:"answer"`
}

// writeOfferMarker records the answer, through a temp file and a rename.
func writeOfferMarker(dir, answer string, now time.Time) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(offerMarker{Asked: now.UTC(), Answer: answer}, "", "  ")
	if err != nil {
		return err
	}
	p := filepath.Join(dir, OfferFile)
	tmp := p + ".envmgr-tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, p); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}
