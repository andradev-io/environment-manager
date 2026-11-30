package main

import (
	"os"

	"github.com/andradev-io/environment-manager/commands/envmgr"
	"github.com/andradev-io/environment-manager/internal/exitcode"
)

func main() {
	//dotfilesInformation := &context.EnvContext{}
	command := envmgr.CreateCommand()
	if err := command.Execute(); err != nil {
		// An ordinary error is printed and exits 1, as always; a typed
		// *exitcode.Error chooses its own code (and may print nothing).
		os.Exit(exitcode.Report(os.Stderr, err))
	}
}
