package service

import (
	"encoding/xml"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// These tests check what each Manager would hand the OS (unit file, plist,
// schtasks and sc arguments) by building it only: nothing is installed, and
// systemctl, launchctl, schtasks and sc never run.

// unixHome and winHome are envmgr homes with spaces, the case a service must
// carry through every platform's quoting.
const (
	unixHome = "/home/jo doe/env mgr"
	winHome  = `C:\Users\Jo Doe\env mgr`
	winBin   = `C:\Program Files\envmgr\envmgr.exe`
)

// systemdExecStart returns the ExecStart value of unit and fails when there
// is not exactly one.
func systemdExecStart(t *testing.T, unit string) string {
	t.Helper()
	var found []string
	for _, line := range strings.Split(unit, "\n") {
		if v, ok := strings.CutPrefix(line, "ExecStart="); ok {
			found = append(found, v)
		}
	}
	if len(found) != 1 {
		t.Fatalf("unit has %d ExecStart lines, want 1:\n%s", len(found), unit)
	}
	return found[0]
}

// A systemd unit installed with a home runs the binary with --home and that
// home in ExecStart, each path with spaces in double quotes, and holds no
// Environment= line: the home travels as the flag on every platform.
func TestSystemdUnitPassesHome(t *testing.T) {
	cfg := Config{Name: "envmgr-parent-serve", Role: RoleParent, BinaryPath: "/opt/env mgr/envmgr", Args: []string{"parent", "serve", "--no-setup"}, Home: unixHome}
	unit, err := systemdUnit(cfg)
	if err != nil {
		t.Fatal(err)
	}
	want := `"/opt/env mgr/envmgr" parent serve --no-setup --home "/home/jo doe/env mgr"`
	if got := systemdExecStart(t, string(unit)); got != want {
		t.Errorf("ExecStart=%s, want ExecStart=%s", got, want)
	}
	if strings.Contains(string(unit), "Environment") {
		t.Errorf("unit sets an environment, want the home as --home only:\n%s", unit)
	}
}

// Without a home nothing about it reaches the unit: no --home, no
// ENVMGR_HOME, not even an empty one.
func TestSystemdUnitWithoutHome(t *testing.T) {
	cfg := Config{Name: "envmgr-agent-run", Role: RoleAgent, BinaryPath: "/usr/local/bin/envmgr", Args: []string{"agent", "run"}}
	unit, err := systemdUnit(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := systemdExecStart(t, string(unit)), "/usr/local/bin/envmgr agent run"; got != want {
		t.Errorf("ExecStart=%s, want ExecStart=%s", got, want)
	}
	for _, s := range []string{"--home", "ENVMGR_HOME", "Environment"} {
		if strings.Contains(string(unit), s) {
			t.Errorf("unit without a home holds %q:\n%s", s, unit)
		}
	}
}

// systemd expands % specifiers and $ variables in arguments even inside
// quotes and reads C escapes: an argument holding them, such as the --home
// path, stays one literal word.
func TestSystemdWordEscapes(t *testing.T) {
	for in, want := range map[string]string{
		"/usr/bin/envmgr":  "/usr/bin/envmgr",
		"/srv/100%":        "/srv/100%%",
		"/srv/$HOME":       "/srv/$$HOME",
		"/srv/a b":         `"/srv/a b"`,
		`/srv/say "hi"`:    `"/srv/say \"hi\""`,
		`/srv/back\slash`:  `"/srv/back\\slash"`,
		"/srv/it's":        `"/srv/it's"`,
		"/srv/a;b":         `"/srv/a;b"`,
		"/srv/tab\there":   `"/srv/tab\x09here"`,
		"/srv/line\nbreak": `"/srv/line\x0abreak"`,
		"":                 `""`,
		"/srv/50% of $x y": `"/srv/50%% of $$x y"`,
	} {
		if got := systemdWord(in); got != want {
			t.Errorf("systemdWord(%q) = %s, want %s", in, got, want)
		}
	}
}

// The program path is the one word where systemd substitutes no variables:
// it resolves specifiers there and runs the path as written. So a $ in the
// binary's path stays single, a % is still doubled and a space still quoted,
// while the arguments after it double both.
func TestSystemdUnitProgramPath(t *testing.T) {
	const home = "/srv/$HOME 100%"
	const args = `parent serve --no-setup --home "/srv/$$HOME 100%%"`
	for bin, want := range map[string]string{
		"/a$b/envmgr":         "/a$b/envmgr",
		"/opt/${X}/envmgr":    "/opt/${X}/envmgr",
		"/srv/100%/envmgr":    "/srv/100%%/envmgr",
		"/opt/env mgr/envmgr": `"/opt/env mgr/envmgr"`,
		"/opt/$x 50%/envmgr":  `"/opt/$x 50%%/envmgr"`,
	} {
		cfg := Config{Name: "envmgr-parent-serve", Role: RoleParent, BinaryPath: bin, Args: []string{"parent", "serve", "--no-setup"}, Home: home}
		unit, err := systemdUnit(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if got := systemdExecStart(t, string(unit)); got != want+" "+args {
			t.Errorf("binary %q: ExecStart=%s, want ExecStart=%s %s", bin, got, want, args)
		}
	}
}

// plist is what a launchd property list says, read back with an XML parser.
type plist struct {
	strings map[string]string // <key> to the <string> after it
	args    []string          // ProgramArguments
}

// parsePlist reads content with encoding/xml, failing on XML that is not
// well-formed, which launchd would refuse.
func parsePlist(t *testing.T, content string) plist {
	t.Helper()
	p := plist{strings: map[string]string{}}
	dec := xml.NewDecoder(strings.NewReader(content))
	var key string
	inArray := false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return p
		}
		if err != nil {
			t.Fatalf("plist is not well-formed XML: %v\n%s", err, content)
		}
		switch el := tok.(type) {
		case xml.StartElement:
			switch el.Name.Local {
			case "array":
				inArray = true
			case "key", "string":
				var text string
				if err := dec.DecodeElement(&text, &el); err != nil {
					t.Fatalf("plist <%s>: %v\n%s", el.Name.Local, err, content)
				}
				switch {
				case el.Name.Local == "key":
					key = text
				case inArray:
					p.args = append(p.args, text)
				default:
					p.strings[key] = text
				}
			}
		case xml.EndElement:
			if el.Name.Local == "array" {
				inArray = false
			}
		}
	}
}

// A launchd agent installed with a home runs the binary with --home and that
// home as separate ProgramArguments strings, a path with spaces intact.
func TestPlistPassesHome(t *testing.T) {
	cfg := Config{Name: "envmgr-agent-run", Role: RoleAgent, BinaryPath: "/Applications/Env Mgr/envmgr", Args: []string{"agent", "run"}, LogFile: unixHome + "/agent/service.log", Home: unixHome}
	p := parsePlist(t, plistContent(cfg))
	if want := []string{"/Applications/Env Mgr/envmgr", "agent", "run", "--home", unixHome}; !slices.Equal(p.args, want) {
		t.Errorf("ProgramArguments = %q, want %q", p.args, want)
	}
	if p.strings["Label"] != cfg.Name || p.strings["StandardOutPath"] != cfg.LogFile || p.strings["StandardErrorPath"] != cfg.LogFile {
		t.Errorf("plist strings %q, want Label %q and both logs %q", p.strings, cfg.Name, cfg.LogFile)
	}
}

// Without a home the plist names none: no --home, no ENVMGR_HOME.
func TestPlistWithoutHome(t *testing.T) {
	cfg := Config{Name: "envmgr-parent-serve", Role: RoleParent, BinaryPath: "/usr/local/bin/envmgr", Args: []string{"parent", "serve", "--no-setup"}, LogFile: "/Users/jo/Library/Application Support/envmgr/parent/service.log"}
	content := plistContent(cfg)
	p := parsePlist(t, content)
	if want := []string{"/usr/local/bin/envmgr", "parent", "serve", "--no-setup"}; !slices.Equal(p.args, want) {
		t.Errorf("ProgramArguments = %q, want %q", p.args, want)
	}
	for _, s := range []string{"--home", "ENVMGR_HOME", "EnvironmentVariables"} {
		if strings.Contains(content, s) {
			t.Errorf("plist without a home holds %q:\n%s", s, content)
		}
	}
}

// The label and the log paths are XML-escaped like the arguments: a home
// holding & or < gives a plist that parses and says exactly that path.
func TestPlistEscapesLabelAndLogPaths(t *testing.T) {
	home := "/Users/jo/R&D <envmgr> \"x\" 'y'"
	cfg := Config{Name: "envmgr&<agent>", Role: RoleAgent, BinaryPath: "/usr/local/bin/envmgr", Args: []string{"agent", "run"}, LogFile: home + "/agent/service.log", Home: home}
	p := parsePlist(t, plistContent(cfg))
	if p.strings["Label"] != cfg.Name {
		t.Errorf("Label = %q, want %q", p.strings["Label"], cfg.Name)
	}
	for _, k := range []string{"StandardOutPath", "StandardErrorPath"} {
		if p.strings[k] != cfg.LogFile {
			t.Errorf("%s = %q, want %q", k, p.strings[k], cfg.LogFile)
		}
	}
	if want := []string{"/usr/local/bin/envmgr", "agent", "run", "--home", home}; !slices.Equal(p.args, want) {
		t.Errorf("ProgramArguments = %q, want %q", p.args, want)
	}
}

// splitWindowsCommandLine splits line the way the Microsoft C runtime and
// Go's os.Args do: the program name runs to its closing quote with no
// escapes; after it, 2n backslashes before a quote give n backslashes and the
// quote opens or closes quoting, 2n+1 give n and a literal quote, and other
// backslashes are literal.
func splitWindowsCommandLine(t *testing.T, line string) []string {
	t.Helper()
	if !strings.HasPrefix(line, `"`) {
		t.Fatalf("command line %s does not start with the quoted binary", line)
	}
	end := strings.IndexByte(line[1:], '"')
	if end < 0 {
		t.Fatalf("command line %s: the binary's quote is not closed", line)
	}
	args := []string{line[1 : 1+end]}
	rest := line[2+end:]
	for i := 0; ; {
		for i < len(rest) && (rest[i] == ' ' || rest[i] == '\t') {
			i++
		}
		if i >= len(rest) {
			return args
		}
		var b strings.Builder
		quoted := false
		for ; i < len(rest); i++ {
			c := rest[i]
			if !quoted && (c == ' ' || c == '\t') {
				break
			}
			switch c {
			case '\\':
				n := 0
				for i < len(rest) && rest[i] == '\\' {
					n++
					i++
				}
				if i < len(rest) && rest[i] == '"' {
					b.WriteString(strings.Repeat(`\`, n/2))
					if n%2 == 1 {
						b.WriteByte('"')
					} else {
						quoted = !quoted
					}
					continue
				}
				b.WriteString(strings.Repeat(`\`, n))
				i-- // the loop steps onto the character after the backslashes
			case '"':
				quoted = !quoted
			default:
				b.WriteByte(c)
			}
		}
		args = append(args, b.String())
	}
}

// A scheduled task cannot carry ENVMGR_HOME: the home reaches it as --home
// in the /TR command line, quoted so that a path with spaces survives.
func TestWindowsTaskPassesHome(t *testing.T) {
	cfg := Config{Name: "envmgr-parent-serve", Role: RoleParent, BinaryPath: winBin, Args: []string{"parent", "serve", "--no-setup"}, Home: winHome, Mode: ModeTask}
	args := taskCreateArgs(cfg)
	tr := flagValue(t, args, "/TR")
	if want := `"C:\Program Files\envmgr\envmgr.exe" parent serve --no-setup --home "C:\Users\Jo Doe\env mgr"`; tr != want {
		t.Errorf("/TR %s, want %s", tr, want)
	}
	if got, want := splitWindowsCommandLine(t, tr), []string{winBin, "parent", "serve", "--no-setup", "--home", winHome}; !slices.Equal(got, want) {
		t.Errorf("/TR %s runs %q, want %q", tr, got, want)
	}
	if flagValue(t, args, "/TN") != cfg.Name || flagValue(t, args, "/SC") != "ONLOGON" {
		t.Errorf("schtasks arguments %q", args)
	}
}

// The Windows service mode gets the same home handling in sc's binPath=.
func TestWindowsServicePassesHome(t *testing.T) {
	cfg := Config{Name: "envmgr-agent-run", Role: RoleAgent, BinaryPath: winBin, Args: []string{"agent", "run"}, Home: winHome, Mode: ModeService}
	args := serviceCreateArgs(cfg)
	if args[0] != "create" || args[1] != cfg.Name {
		t.Fatalf("sc arguments %q, want create %s ...", args, cfg.Name)
	}
	binPath := flagValue(t, args, "binPath=")
	if got, want := splitWindowsCommandLine(t, binPath), []string{winBin, "agent", "run", "--home", winHome}; !slices.Equal(got, want) {
		t.Errorf("binPath= %s runs %q, want %q", binPath, got, want)
	}
}

// Without a home the task and the service run the binary as before: no
// --home and no ENVMGR_HOME.
func TestWindowsWithoutHome(t *testing.T) {
	cfg := Config{Name: "envmgr-agent-run", Role: RoleAgent, BinaryPath: winBin, Args: []string{"agent", "run"}}
	want := `"C:\Program Files\envmgr\envmgr.exe" agent run`
	if tr := flagValue(t, taskCreateArgs(cfg), "/TR"); tr != want {
		t.Errorf("/TR %s, want %s", tr, want)
	}
	if bp := flagValue(t, serviceCreateArgs(cfg), "binPath="); bp != want {
		t.Errorf("binPath= %s, want %s", bp, want)
	}
}

// windowsArg output reads back unchanged, also for the cases the C runtime
// rules make awkward: quotes, backslashes before a quote or at the end of a
// quoted argument, an empty argument, tabs.
func TestWindowsArgRoundTrip(t *testing.T) {
	in := []string{
		"plain", `C:\no\spaces`, `C:\with space\`, `C:\with space\\`, `a"b`, `a\"b`, `a\\"b c`,
		`\\server\share\my dir`, "", "tab\there", `trailing\`, `"`, `\`, `C:\`, "100% $x",
	}
	line := windowsCommandLine(winBin, in)
	if got, want := splitWindowsCommandLine(t, line), append([]string{winBin}, in...); !slices.Equal(got, want) {
		t.Errorf("%s reads back as %q, want %q", line, got, want)
	}
}

// flagValue returns the argument after name in args.
func flagValue(t *testing.T, args []string, name string) string {
	t.Helper()
	i := slices.Index(args, name)
	if i < 0 || i+1 >= len(args) {
		t.Fatalf("arguments %q have no value for %s", args, name)
	}
	return args[i+1]
}

// NewConfig runs the role's foreground command, passes the home through and
// puts the log in the role's own folder, made absolute.
func TestNewConfig(t *testing.T) {
	home := filepath.Join(t.TempDir(), "env mgr")
	for _, tc := range []struct {
		role Role
		dir  string
		args []string
	}{
		{RoleParent, filepath.Join(home, "parent"), []string{"parent", "serve", "--no-setup"}},
		{RoleAgent, filepath.Join(home, "agent"), []string{"agent", "run"}},
	} {
		cfg, err := NewConfig(tc.role, "/bin/envmgr", home, tc.dir, ModeTask)
		if err != nil {
			t.Fatalf("%s: %v", tc.role, err)
		}
		if cfg.Name != ServiceName(tc.role) || cfg.Role != tc.role || cfg.BinaryPath != "/bin/envmgr" || cfg.Home != home || cfg.Mode != ModeTask {
			t.Errorf("%s: config %+v", tc.role, cfg)
		}
		if !slices.Equal(cfg.Args, tc.args) {
			t.Errorf("%s: Args %q, want %q", tc.role, cfg.Args, tc.args)
		}
		if want := filepath.Join(tc.dir, "service.log"); cfg.LogFile != want {
			t.Errorf("%s: LogFile %q, want %q", tc.role, cfg.LogFile, want)
		}
	}
	if _, err := NewConfig("nobody", "/bin/envmgr", "", home, ""); err == nil {
		t.Error("NewConfig accepted an unknown role")
	}
}

// A relative role folder gives an absolute log path in the folder the install
// ran from: the service starts in another folder, where the relative path
// would name another file.
func TestNewConfigMakesARelativeLogPathAbsolute(t *testing.T) {
	dir := t.TempDir()
	roleDir := filepath.Join("env mgr", "agent")
	if err := os.MkdirAll(filepath.Join(dir, roleDir), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := NewConfig(RoleAgent, "/bin/envmgr", "", roleDir, ModeTask)
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(cfg.LogFile) {
		t.Fatalf("LogFile %q is relative, want it absolute", cfg.LogFile)
	}
	if want := filepath.Join(wd, roleDir, "service.log"); cfg.LogFile != want {
		t.Errorf("LogFile %q, want %q", cfg.LogFile, want)
	}
	got, err := os.Stat(filepath.Dir(cfg.LogFile))
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.Stat(filepath.Join(dir, roleDir))
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(got, want) {
		t.Errorf("LogFile %q is not in %q", cfg.LogFile, filepath.Join(dir, roleDir))
	}
}

// A relative ENVMGR_HOME is made absolute for the service, which starts in
// another folder; an unset one gives no home at all.
func TestHomeFromEnv(t *testing.T) {
	t.Setenv("ENVMGR_HOME", "")
	if got, err := HomeFromEnv(); got != "" || err != nil {
		t.Errorf("unset: %q %v, want no home", got, err)
	}
	t.Setenv("ENVMGR_HOME", filepath.Join("rel", "env mgr"))
	want, err := filepath.Abs(filepath.Join("rel", "env mgr"))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := HomeFromEnv(); got != want || err != nil {
		t.Errorf("relative: %q %v, want %q", got, err, want)
	}
}

// UseHome makes --home the process's ENVMGR_HOME (absolute), and an empty
// flag leaves ENVMGR_HOME alone.
func TestUseHome(t *testing.T) {
	before := filepath.Join(t.TempDir(), "before")
	t.Setenv("ENVMGR_HOME", before)
	if err := UseHome(""); err != nil || os.Getenv("ENVMGR_HOME") != before {
		t.Errorf("UseHome(\"\"): %v, ENVMGR_HOME %q, want it left at %q", err, os.Getenv("ENVMGR_HOME"), before)
	}
	flag := filepath.Join(t.TempDir(), "env mgr")
	if err := UseHome(flag); err != nil || os.Getenv("ENVMGR_HOME") != flag {
		t.Errorf("UseHome(%q): %v, ENVMGR_HOME %q", flag, err, os.Getenv("ENVMGR_HOME"))
	}
	want, err := filepath.Abs("rel")
	if err != nil {
		t.Fatal(err)
	}
	if err := UseHome("rel"); err != nil || os.Getenv("ENVMGR_HOME") != want {
		t.Errorf("UseHome(rel): %v, ENVMGR_HOME %q, want %q", err, os.Getenv("ENVMGR_HOME"), want)
	}
}
