package installcmd

import (
	gocontext "context"
	"fmt"
	"io"
	"os"
	"sync"

	ipkg "github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/install"
	"github.com/andradev-io/environment-manager/internal/prompt"
)

// Seams are the parts of the machine that the install command takes from
// its caller. A nil field is the real machine. Only Go code sets them (no
// flag, file or environment variable): the packages command passes zero
// Seams; its tests pass a fake service and a fake engine host.
type Seams struct {
	// Service returns the package service; nil: the real one on
	// os.Environ().
	Service func() (*ipkg.Service, error)
	// Host returns the engine's view of the machine (which programs it
	// starts); nil: &install.Host{}, the real machine.
	Host func() *install.Host
}

// deps is everything the command takes from the machine; tests replace it.
type deps struct {
	service func() (*ipkg.Service, error)
	host    func() *install.Host
	// terminal reports whether stdin and stderr are both terminals.
	terminal func() bool
	// stdin is the terminal given to installers and sudo (attended runs).
	stdin func() *os.File
	// discard throws away input typed ahead of a question (called right
	// before each question); an error matches prompt.ErrStaleInput.
	discard func(w io.Writer) error
	// confirm asks a yes/no question on w (default no). A cancelled ctx
	// returns ctx.Err().
	confirm func(ctx gocontext.Context, w io.Writer, question string) (bool, error)
	// signals replaces the OS signals (tests); nil subscribes to them.
	signals <-chan os.Signal
	// exit ends the process at a second signal that nothing holds.
	exit func(int)
	// handled (tests) receives the count after each signal is handled.
	handled chan<- int
}

// discardedNote is printed when typed-ahead input was thrown away.
const discardedNote = "  (what was typed before this question was discarded; answer now)"

func defaultDeps(s Seams) deps {
	// One reader of stdin for every question of a run, made only when a
	// question is asked. It reads one byte at a time with nothing buffered,
	// so an answer never takes input meant for sudo or a package manager.
	var once sync.Once
	var in *prompt.Reader
	reader := func() *prompt.Reader {
		once.Do(func() { in = prompt.NewReader(os.Stdin) })
		return in
	}
	d := deps{
		service: s.Service,
		host:    s.Host,
		terminal: func() bool {
			return prompt.IsTerminal(os.Stdin) && prompt.IsTerminal(os.Stderr)
		},
		stdin: func() *os.File { return os.Stdin },
		discard: func(w io.Writer) error {
			n, err := reader().DiscardTypedAhead()
			if err != nil {
				return err
			}
			if n > 0 {
				fmt.Fprintln(w, discardedNote)
			}
			return nil
		},
		confirm: func(ctx gocontext.Context, w io.Writer, question string) (bool, error) {
			p := &prompt.Prompter{In: reader(), Out: w}
			return p.Confirm(ctx, question)
		},
		exit: os.Exit,
	}
	if d.service == nil {
		d.service = func() (*ipkg.Service, error) { return &ipkg.Service{Environ: os.Environ()}, nil }
	}
	if d.host == nil {
		d.host = func() *install.Host { return &install.Host{} }
	}
	return d
}

// lockedWriter serialises writes to a writer that is not a file (tests):
// the signal handler writes from its own goroutine. An *os.File is returned
// as it is, so that installers get the terminal itself.
func lockedWriter(w io.Writer) io.Writer {
	if _, ok := w.(*os.File); ok {
		return w
	}
	return &syncWriter{w: w}
}

type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}
