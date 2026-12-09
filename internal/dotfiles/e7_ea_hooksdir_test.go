package dotfiles

// E7 fix round, finding 3: the empty hooks folder must not lie inside the
// repository where it really is (links and junctions resolved), not only by
// name, so that a hardened pull is safe also for a repository registered
// without CheckRepoDir; a folder that cannot be resolved is refused.

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// dirLink makes link lead to the folder target: a junction on Windows (no
// special rights needed), a symlink elsewhere.
func dirLink(t *testing.T, link, target string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		junction(t, link, target)
		return
	}
	symlink(t, target, link)
}

// The hardened runs of a repository (given by folder, not registered),
// with s's ENVMGR_HOME.
func hardenedRunsIn(repo string) map[string]func(ctx context.Context, s Service) error {
	return map[string]func(ctx context.Context, s Service) error{
		"RepoState": func(ctx context.Context, s Service) error {
			_, err := s.RepoState(ctx, repo, GitOptions{})
			return err
		},
		"pull": func(ctx context.Context, s Service) error {
			_, err := s.Pull(ctx, repo, io.Discard, GitOptions{Hardened: true, NoPrompt: true})
			return err
		},
		"plan id": func(ctx context.Context, s Service) error {
			_, err := s.Link(ctx, LinkOptions{Dir: repo, DryRun: true, Copy: true, WantPlanID: true})
			return err
		},
	}
}

func TestHooksDirReallyInsideRepository(t *testing.T) {
	for _, tc := range []struct {
		name string
		// setup returns the service, the repository folder to give, and the
		// repository's real folder (whose content must not change)
		setup func(t *testing.T, w world) (Service, string, string)
	}{
		{"ENVMGR_HOME is a link into the repository", func(t *testing.T, w world) (Service, string, string) {
			state := filepath.Join(w.repo, "state")
			if err := os.MkdirAll(state, 0o700); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(w.root, "envmgr-home")
			dirLink(t, link, state)
			return Service{Store: Store{Dir: link}, Home: w.home, RealHome: w.realHome, Env: w.env}, w.repo, w.repo
		}},
		{"the repository folder is a link to a folder holding ENVMGR_HOME", func(t *testing.T, w world) (Service, string, string) {
			real := filepath.Dir(w.envmgr) // ~/.config, which holds envmgr
			write(t, filepath.Join(real, ManifestFile), `{"links": [`+threeLinks+`]}`)
			if err := os.MkdirAll(filepath.Join(real, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(w.root, "repo-link")
			dirLink(t, link, real)
			return Service{Store: Store{Dir: w.envmgr}, Home: w.home, RealHome: w.realHome, Env: w.env}, link, real
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			write(t, filepath.Join(w.repo, ManifestFile), `{"links": [`+threeLinks+`]}`)
			if err := os.MkdirAll(filepath.Join(w.repo, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
			s, repo, real := tc.setup(t, w)
			rec := fakeGit(t, fakeGitClean)
			before := snapshot(t, real)
			for name, run := range hardenedRunsIn(repo) {
				if err := run(context.Background(), s); !errors.Is(err, ErrHooksDirNotEmpty) {
					t.Fatalf("%s: %v, want ErrHooksDirNotEmpty", name, err)
				}
			}
			if calls := rec.calls(t); len(calls) != 0 {
				t.Fatalf("git ran: %q", argvs(calls))
			}
			sameSnapshot(t, "the repository", before, snapshot(t, real))
		})
	}
}

// A repository folder (or hooks folder) that cannot be resolved is refused:
// where it really is cannot be compared.
func TestHooksDirUnresolvedRepositoryRefused(t *testing.T) {
	home := t.TempDir()
	gone := filepath.Join(t.TempDir(), "gone")
	if err := os.Mkdir(gone, 0o755); err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(t.TempDir(), "repo")
	dirLink(t, repo, gone)
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	if _, err := noHooksDir(home, repo); !errors.Is(err, ErrHooksDirNotEmpty) {
		t.Fatalf("noHooksDir with a repository link leading nowhere: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(home, NoHooksDir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the refused hooks folder was made: %v", err)
	}
	dir, err := noHooksDir(home, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := checkHooksDir(dir, repo); !errors.Is(err, ErrHooksDirNotEmpty) {
		t.Fatalf("checkHooksDir with a repository link leading nowhere: %v", err)
	}
}
