package types

import (
	"github.com/andradev-io/environment-manager/types/interfaces"
)

type CommandDefinition struct {
	interfaces.CommandDefinition
}

type CobraHelpOptions struct {
	Title string
}
