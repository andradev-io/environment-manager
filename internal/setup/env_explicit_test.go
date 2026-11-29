package setup

import "testing"

func TestEnvStepExplicit(t *testing.T) {
	var nilEnv *Env
	if nilEnv.StepExplicit(IDDotfiles) || (&Env{}).StepExplicit(IDDotfiles) {
		t.Fatal("no --step: nothing is explicit")
	}
	env := &Env{Explicit: map[ID]bool{IDDotfiles: true}}
	if !env.StepExplicit(IDDotfiles) || env.StepExplicit(IDHook) {
		t.Fatal("StepExplicit does not follow Explicit")
	}
}
