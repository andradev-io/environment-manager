package tui

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"

	tea "github.com/charmbracelet/bubbletea"
)

// terminalCommand runs a program the TUI hands the terminal to ("gopass
// setup", "gopass clone", later an installer). It implements tea.ExecCommand
// and is run with tea.Exec, so Bubble Tea releases the terminal first and
// takes it back afterwards.
//
// Plain tea.ExecProcess would restore the alternate screen as soon as the
// child ends and hide its output at once, so Run waits for Enter after the
// child, whatever its result. Enter, not any key: the terminal is in line
// mode while released.
//
// The child's stdout and stderr are the terminal file given to
// newTerminalCommand (envmgr's stderr), set before Bubble Tea could fill
// them in: never envmgr's stdout, which the shell evaluates. Its stdin is
// left to Bubble Tea, which passes its terminal input (also when envmgr's
// stdin is redirected).
type terminalCommand struct {
	cmd   *exec.Cmd
	term  *os.File
	name  string   // what is run, for the messages ("gopass setup")
	intro []string // lines printed before the child starts
	stdin io.Reader
}

var _ tea.ExecCommand = (*terminalCommand)(nil)

// windowsCtrlCExit is the exit code of a Windows console program ended by
// Ctrl-C (STATUS_CONTROL_C_EXIT).
const windowsCtrlCExit = 0xC000013A

// errNoTerminal: there is no terminal to hand to a program.
var errNoTerminal = errors.New("no terminal to run it in")

// newTerminalCommand prepares cmd (not started) to run attached to term.
// name never holds an argument that could be sensitive (a clone URL).
func newTerminalCommand(cmd *exec.Cmd, term *os.File, name string, intro ...string) (*terminalCommand, error) {
	if term == nil {
		return nil, errNoTerminal
	}
	cmd.Stdout, cmd.Stderr = term, term
	return &terminalCommand{cmd: cmd, term: term, name: name, intro: intro}, nil
}

// SetStdin keeps Bubble Tea's terminal input for the child and the pause.
func (c *terminalCommand) SetStdin(r io.Reader) {
	c.stdin = r
	if c.cmd.Stdin == nil {
		c.cmd.Stdin = r
	}
}

// SetStdout is ignored: the child writes to the terminal file, never to the
// program's output stream.
func (c *terminalCommand) SetStdout(io.Writer) {}

// SetStderr is ignored for the same reason.
func (c *terminalCommand) SetStderr(io.Writer) {}

// Run runs the child, says how it ended, waits for Enter (or the end of the
// input) and returns the child's error.
func (c *terminalCommand) Run() error {
	for _, l := range c.intro {
		fmt.Fprintln(c.term, "envmgr: "+l)
	}
	err := c.cmd.Run()
	fmt.Fprintln(c.term, "envmgr: "+c.outcome(err))
	fmt.Fprint(c.term, "envmgr: press Enter to return to envmgr ")
	waitForEnter(c.stdin)
	return err
}

// outcome is one line about how the child ended. It never quotes the
// child's arguments.
func (c *terminalCommand) outcome(err error) string { return endedText(c.name, err) }

// endedText says how the program name ended (err from its Run).
func endedText(name string, err error) string {
	var exit *exec.ExitError
	switch {
	case err == nil:
		return name + " finished"
	case errors.As(err, &exit) && exit.ExitCode() == -1:
		// Unix: ended by a signal (Ctrl-C sends SIGINT to the terminal's
		// foreground group), e.g. "signal: interrupt".
		return fmt.Sprintf("%s was interrupted (%s)", name, printable(exit.String()))
	case errors.As(err, &exit) && uint32(exit.ExitCode()) == windowsCtrlCExit:
		return name + " was interrupted (Ctrl-C)"
	case errors.As(err, &exit):
		return fmt.Sprintf("%s ended with exit code %d", name, exit.ExitCode())
	default:
		return name + " could not be run: " + printable(err.Error())
	}
}

// waitForEnter reads r up to a newline or the end of the input, one byte at
// a time so that nothing after the line is taken, and discards what it read.
func waitForEnter(r io.Reader) {
	if r == nil {
		return
	}
	var b [1]byte
	for {
		n, err := r.Read(b[:])
		if n == 1 && b[0] == '\n' {
			return
		}
		if err != nil {
			return
		}
	}
}
