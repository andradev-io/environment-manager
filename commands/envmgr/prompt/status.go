package promptcmd

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/spf13/cobra"
)

const (
	formatText = "text"
	formatJSON = "json"

	// maxCurrentFile bounds what is read of the current-server file.
	maxCurrentFile = 4096
)

// status is what the prompt shows; its JSON names are a contract for the
// tools that read them.
type status struct {
	Segment string `json:"segment"`
	Profile string `json:"profile"`
	Server  string `json:"server"`
	Write   bool   `json:"write"`
}

// readStatus finds what the snippets in snippet.go find, in the same order. It
// reads the environment and one small file; anything unreadable counts as absent.
func readStatus() status {
	var access string
	name := os.Getenv("ENVMGR_PROFILE")
	server := os.Getenv(configsrc.EnvServerName)
	switch {
	case server != "":
	case os.Getenv(configsrc.EnvServer) != "":
		server = "env-url"
	default:
		server, access = currentServer()
	}
	s := status{Profile: filterName(name), Server: filterName(server)}
	s.Write = s.Server != "" && access == "write"
	var parts []string
	if s.Profile != "" {
		parts = append(parts, "envmgr:"+s.Profile)
	}
	if s.Server != "" {
		part := "cfg:" + s.Server
		if s.Write {
			part += "!"
		}
		parts = append(parts, part)
	}
	s.Segment = strings.Join(parts, " ")
	return s
}

// currentServer returns the first two words of the first line of the
// current-server file in the envmgr home.
func currentServer() (server, access string) {
	home, err := profile.DefaultDir()
	if err != nil {
		return "", ""
	}
	path := filepath.Join(home, configsrc.CurrentServerFile)
	// Only a regular file: opening a pipe would block the prompt.
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return "", ""
	}
	f, err := os.Open(path)
	if err != nil {
		return "", ""
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxCurrentFile))
	if err != nil {
		return "", ""
	}
	line, _, _ := strings.Cut(string(b), "\n")
	words := strings.FieldsFunc(line, func(r rune) bool { return r == ' ' || r == '\t' || r == '\r' })
	if len(words) > 0 {
		server = words[0]
	}
	// The shells put any further words in a third variable.
	if len(words) > 1 {
		access = words[1]
	}
	return server, access
}

// filterName drops every character that nameChars does not list.
func filterName(s string) string {
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune(nameChars, r) {
			return r
		}
		return -1
	}, s)
}

func writeStatus(w io.Writer, format string) error {
	if format != formatText && format != formatJSON {
		return fmt.Errorf("unknown format %q: use %s or %s", format, formatText, formatJSON)
	}
	s := readStatus()
	if s.Segment == "" {
		return nil
	}
	if format == formatJSON {
		return json.NewEncoder(w).Encode(s)
	}
	_, err := fmt.Fprintln(w, s.Segment)
	return err
}

// createStatusCommand builds `envmgr prompt status`.
func createStatusCommand() *cobra.Command {
	var format string
	command := &cobra.Command{
		Use:   "status",
		Short: "Print the active profile and config server, for prompts and status bars",
		Long: `Print the text the envmgr prompt shows, for a prompt or status bar tool:

  envmgr:homel4b cfg:home

A server with write access ends in "!": cfg:home-admin!  There is no color.
When no profile is active and no config server is current, nothing is printed
(in either format) and the exit code is 0.

--format json prints one object: segment (the text above), profile and server
(names, "" when absent) and write (true for write access).

Only names are shown, from ENVMGR_PROFILE, ENVMGR_CONFIG_SERVER,
ENVMGR_CONFIG_URL (shown as env-url) and the current server file in the envmgr
home. No network is used and no secret is read.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cmd.SilenceUsage = true
			return writeStatus(cmd.OutOrStdout(), format)
		},
	}
	command.Flags().StringVar(&format, "format", formatText, "output format: text or json")
	return command
}
