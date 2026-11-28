package main

import (
	"fmt"
	"os"

	"github.com/andradev-io/environment-manager/commands/envmgr"
)

func main() {
	//dotfilesInformation := &context.EnvContext{}
	command := envmgr.CreateCommand()
	if err := command.Execute(); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
