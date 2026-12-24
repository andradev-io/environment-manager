package configsrc

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// EnvServerName selects a named server in one shell, over the current one.
const EnvServerName = "ENVMGR_CONFIG_SERVER"

// AccessRead is the only access level so far: an API key that reads.
const AccessRead = "read"

const (
	serversFile = "config-servers.json"
	// CurrentServerFile holds "<name> <access>" of the current server, so a
	// shell prompt can show it without starting envmgr.
	CurrentServerFile = "config-server.current"
)

var serverNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// NamedServer is one entry: a config server URL and the kind of access.
type NamedServer struct {
	URL    string `json:"url"`
	Access string `json:"access"`
}

// Servers is the content of <envmgr home>/config-servers.json.
type Servers struct {
	Current string                 `json:"current,omitempty"`
	Servers map[string]NamedServer `json:"servers"`
}

// ValidServerName reports whether s can name a server. Such a name never
// holds "://", so it cannot be mistaken for a URL.
func ValidServerName(s string) bool { return serverNameRe.MatchString(s) }

// LoadServers reads the named servers of the envmgr home dir. A missing file
// is an empty list.
func LoadServers(dir string) (Servers, error) {
	out := Servers{Servers: map[string]NamedServer{}}
	b, err := os.ReadFile(filepath.Join(dir, serversFile))
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return out, fmt.Errorf("%s: %w", filepath.Join(dir, serversFile), err)
	}
	if out.Servers == nil {
		out.Servers = map[string]NamedServer{}
	}
	// The file can be edited by hand: check it like new input.
	for name, s := range out.Servers {
		u, err := NormalizeServer(s.URL)
		if !ValidServerName(name) || err != nil {
			return out, fmt.Errorf("%s: invalid server entry %q", filepath.Join(dir, serversFile), name)
		}
		s.URL = u
		if s.Access == "" {
			s.Access = AccessRead
		}
		out.Servers[name] = s
	}
	return out, nil
}

// Names lists the servers in order.
func (s Servers) Names() []string {
	n := make([]string, 0, len(s.Servers))
	for k := range s.Servers {
		n = append(n, k)
	}
	sort.Strings(n)
	return n
}

// Save writes the list and the prompt file next to it.
func (s Servers) Save(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := replaceFile(filepath.Join(dir, serversFile), append(b, '\n')); err != nil {
		return err
	}
	cur := filepath.Join(dir, CurrentServerFile)
	e, ok := s.Servers[s.Current]
	if !ok {
		if err := os.Remove(cur); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	access := e.Access
	if access != AccessRead {
		access = "write" // never put text from the file in front of a prompt
	}
	return replaceFile(cur, []byte(s.Current+" "+access+"\n"))
}

func replaceFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// ResolveServer picks the server for a command. flag is --server: a name or a
// URL. Without it: $ENVMGR_CONFIG_SERVER (a name), then $ENVMGR_CONFIG_URL,
// then the current named server. from says which one answered; name is empty
// for a plain URL.
//
// Naming a server does not let $ENVMGR_CONFIG_API_KEY go to it: that rule
// (envKeyFor) is unchanged.
func ResolveServer(dir, flag string) (url, name, from string, err error) {
	pick := func(value, source string) (string, string, string, error) {
		if strings.Contains(value, "://") {
			u, err := NormalizeServer(value)
			return u, "", source, err
		}
		list, err := LoadServers(dir)
		if err != nil {
			return "", "", "", err
		}
		e, ok := list.Servers[value]
		if !ok {
			return "", "", "", fmt.Errorf("no config server named %q (%s); see \"envmgr config server list\", or pass an https:// URL", value, source)
		}
		return e.URL, value, source, nil
	}
	if flag != "" {
		return pick(flag, "--server")
	}
	if v := os.Getenv(EnvServerName); v != "" {
		return pick(v, "$"+EnvServerName)
	}
	if v := os.Getenv(EnvServer); v != "" {
		u, err := NormalizeServer(v)
		return u, "", "$" + EnvServer, err
	}
	list, err := LoadServers(dir)
	if err != nil {
		return "", "", "", err
	}
	if list.Current != "" {
		return pick(list.Current, "current server")
	}
	return "", "", "", errors.New("no config server: run \"envmgr config server add <name> --url <https://host>\", pass --server, or set $" + EnvServer)
}
