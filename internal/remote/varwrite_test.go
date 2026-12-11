package remote

import (
	"strings"
	"testing"
)

// A parent may not write a variable the child could never activate: a name in
// envmgr's own ENVMGR_ namespace, or a value with a NUL byte. The refusal
// names the variable and never carries the value.
func TestCheckVarWrite(t *testing.T) {
	cases := []struct {
		name, value, want string
	}{
		{"API_URL", "https://example.test", ""},
		{"API_URL", "", ""},
		{"MY_ENVMGR_HOME", "x", ""},
		{"ENVMGR_HOME", "/tmp/elsewhere", `variable "ENVMGR_HOME" uses the reserved ENVMGR_ prefix`},
		{"envmgr_pinned", "1", `variable "envmgr_pinned" uses the reserved ENVMGR_ prefix`},
		{"API_URL", "s3cr3t\x00tail", `value of "API_URL" contains a NUL byte`},
	}
	for _, tc := range cases {
		err := CheckVarWrite(tc.name, tc.value)
		got := ""
		if err != nil {
			got = err.Error()
		}
		if got != tc.want {
			t.Errorf("CheckVarWrite(%q, %q) = %q, want %q", tc.name, tc.value, got, tc.want)
		}
		if err != nil && tc.value != "" && strings.Contains(got, strings.Split(tc.value, "\x00")[0]) {
			t.Errorf("CheckVarWrite(%q) error carries the value: %q", tc.name, got)
		}
	}
}

// The child re-checks every set and put (Job.Validate runs in ExecuteJob and
// in Hub.Relay), whatever the hub sent.
func TestValidateRefusesReservedAndNULWrites(t *testing.T) {
	cases := []struct {
		job  Job
		want string
	}{
		{Job{Op: OpSet, Args: JobArgs{Profile: "dev", Var: "ENVMGR_HOME", Value: ptr("/x")}}, `variable "ENVMGR_HOME" uses the reserved ENVMGR_ prefix`},
		{Job{Op: OpSet, Args: JobArgs{Profile: "dev", Var: "API_URL", Value: ptr("a\x00b")}}, `value of "API_URL" contains a NUL byte`},
		{Job{Op: OpPut, Args: JobArgs{Profile: "dev", Vars: map[string]string{"ENVMGR_X": "1", "B": "x\x00", "A": "ok"}}}, `value of "B" contains a NUL byte`},
		{Job{Op: OpPut, Args: JobArgs{Profile: "dev", Vars: map[string]string{"ENVMGR_X": "1", "A": "ok"}}}, `variable "ENVMGR_X" uses the reserved ENVMGR_ prefix`},
	}
	for i, tc := range cases {
		err := tc.job.Validate()
		if err == nil || err.Error() != tc.want {
			t.Errorf("case %d (%s): Validate() = %v, want %q", i, tc.job.Op, err, tc.want)
		}
	}
	ok := []Job{
		{Op: OpSet, Args: JobArgs{Profile: "dev", Var: "API_URL", Value: ptr("")}},
		{Op: OpPut, Args: JobArgs{Profile: "dev", Vars: map[string]string{"API_URL": "https://example.test"}}},
		{Op: OpPut, Args: JobArgs{Profile: "dev"}},
	}
	for i, j := range ok {
		if err := j.Validate(); err != nil {
			t.Errorf("ok case %d (%s): Validate() = %v", i, j.Op, err)
		}
	}
}
