// Command fakegopass stands in for gopass in the internal/secrets tests. It
// never touches a real store. FAKE_GOPASS_SCRIPT names a JSON script: the
// first rule whose args equal the command line decides stdout, stderr, exit
// code, a delay and an optional grandchild process. Every call appends its
// argv, environment and stdin to the script's log file.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"time"
)

const sleepCommand = "__fake_sleep__"

type rule struct {
	Args    []string `json:"args"`
	Stdout  string   `json:"stdout"`
	Stderr  string   `json:"stderr"`
	Exit    int      `json:"exit"`
	SleepMS int      `json:"sleep_ms"`
	// Grandchild is "" (none), "detached" (no inherited pipes) or "hold-pipes"
	// (inherits stdout and stderr). Its pid is written to PIDFile.
	Grandchild        string `json:"grandchild"`
	GrandchildSeconds int    `json:"grandchild_seconds"`
	PIDFile           string `json:"pid_file"`
}

type script struct {
	Log   string `json:"log"`
	Rules []rule `json:"rules"`
}

type logEntry struct {
	Args  []string `json:"args"`
	Env   []string `json:"env"`
	Stdin string   `json:"stdin"`
	PID   int      `json:"pid"`
	PGRP  int      `json:"pgrp"`
}

func main() {
	if len(os.Args) == 3 && os.Args[1] == sleepCommand {
		seconds, _ := strconv.Atoi(os.Args[2])
		time.Sleep(time.Duration(seconds) * time.Second)
		return
	}
	s, err := loadScript(os.Getenv("FAKE_GOPASS_SCRIPT"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "fake gopass:", err)
		os.Exit(98)
	}
	if err := appendLog(s.Log); err != nil {
		fmt.Fprintln(os.Stderr, "fake gopass:", err)
		os.Exit(98)
	}
	r, ok := s.match(os.Args[1:])
	if !ok {
		fmt.Fprintf(os.Stderr, "fake gopass: no rule for %q\n", os.Args[1:])
		os.Exit(97)
	}
	os.Exit(r.play())
}

func loadScript(path string) (script, error) {
	var s script
	data, err := os.ReadFile(path)
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal(data, &s)
}

func (s script) match(args []string) (rule, bool) {
	for _, r := range s.Rules {
		if slices.Equal(r.Args, args) {
			return r, true
		}
	}
	return rule{}, false
}

func appendLog(path string) error {
	stdin, _ := io.ReadAll(os.Stdin)
	entry := logEntry{Args: os.Args[1:], Env: os.Environ(), Stdin: string(stdin), PID: os.Getpid(), PGRP: processGroup()}
	line, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(line, '\n'))
	return err
}

func (r rule) play() int {
	if err := r.startGrandchild(); err != nil {
		fmt.Fprintln(os.Stderr, "fake gopass: grandchild:", err)
		return 96
	}
	fmt.Fprint(os.Stdout, r.Stdout)
	fmt.Fprint(os.Stderr, r.Stderr)
	time.Sleep(time.Duration(r.SleepMS) * time.Millisecond)
	return r.Exit
}

func (r rule) startGrandchild() error {
	if r.Grandchild == "" {
		return nil
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(self, sleepCommand, strconv.Itoa(r.GrandchildSeconds))
	hideWindow(cmd)
	if r.Grandchild == "hold-pipes" {
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	tmp := r.PIDFile + ".tmp"
	if err := os.WriteFile(tmp, []byte(strconv.Itoa(cmd.Process.Pid)), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, r.PIDFile)
}
