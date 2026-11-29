package plan

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

var updateGolden = flag.Bool("update", false, "rewrite testdata/plans/*")

// TestPlanGoldens (D1): for every platform fixture, the plan of the fixture
// package file equals its golden text and JSON: source choice, argv,
// elevation, reasons.
func TestPlanGoldens(t *testing.T) {
	dir := filepath.Join("testdata", "plans")
	if *updateGolden {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, fx := range loadFixtures(t) {
		t.Run(fx.name, func(t *testing.T) {
			p := mustBuild(t, fixtureInput(t, fx))
			var text, js bytes.Buffer
			if err := RenderText(&text, p); err != nil {
				t.Fatal(err)
			}
			if err := RenderJSON(&js, p); err != nil {
				t.Fatal(err)
			}
			checkGolden(t, filepath.Join(dir, fx.name+".txt"), text.Bytes())
			checkGolden(t, filepath.Join(dir, fx.name+".json"), js.Bytes())
		})
	}
}

func checkGolden(t *testing.T, path string, got []byte) {
	t.Helper()
	if *updateGolden {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update to create it)", err)
	}
	want = bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n"))
	if !bytes.Equal(got, want) {
		t.Errorf("%s differs:\n%s", path, got)
	}
}

// TestDeterminism: the same input gives the same plan, id and output, run
// after run (map iteration order is random in Go).
func TestDeterminism(t *testing.T) {
	for _, fx := range loadFixtures(t) {
		in := fixtureInput(t, fx)
		first := mustBuild(t, in)
		var firstText bytes.Buffer
		if err := RenderText(&firstText, first); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 20; i++ {
			p := mustBuild(t, fixtureInput(t, fx))
			if !reflect.DeepEqual(p, first) {
				t.Fatalf("%s: run %d gave another plan", fx.name, i)
			}
			if p.ID() != first.ID() {
				t.Fatalf("%s: run %d gave another id", fx.name, i)
			}
			var text bytes.Buffer
			if err := RenderText(&text, p); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(text.Bytes(), firstText.Bytes()) {
				t.Fatalf("%s: run %d rendered differently", fx.name, i)
			}
		}
	}
}

// TestBuildDoesNotChangeInput: Build leaves its input as it was.
func TestBuildDoesNotChangeInput(t *testing.T) {
	for _, fx := range loadFixtures(t) {
		in := fixtureInput(t, fx)
		before := fixtureInput(t, fx)
		p := mustBuild(t, in)
		if !reflect.DeepEqual(in, before) {
			t.Fatalf("%s: Build changed its input", fx.name)
		}
		// Changing the plan's managers does not reach the input.
		if len(p.Managers) > 0 {
			p.Managers[0].Path = "changed"
			if in.Managers[0].Path == "changed" {
				t.Fatalf("%s: the plan shares Managers with the input", fx.name)
			}
		}
	}
}
