package setup

import (
	"fmt"
	"sort"
	"strings"
)

// declared is every id, in the plan's order (section 3.2). The order breaks
// ties between steps that After does not order.
var declared = []ID{IDCheck, IDDotfiles, IDPackages, IDSecrets, IDLink, IDProfiles, IDHook}

// DeclaredIDs returns every declared id in the plan's order.
func DeclaredIDs() []ID { return append([]ID(nil), declared...) }

func rank(id ID) int {
	for i, d := range declared {
		if d == id {
			return i
		}
	}
	return -1
}

// ParseID returns the declared id named s (as typed on the command line).
func ParseID(s string) (ID, error) {
	id := ID(strings.ToLower(strings.TrimSpace(s)))
	if rank(id) < 0 {
		return "", fmt.Errorf("unknown step %q (steps: %s)", s, idList(declared))
	}
	return id, nil
}

func idList(ids []ID) string {
	s := make([]string, len(ids))
	for i, id := range ids {
		s[i] = string(id)
	}
	return strings.Join(s, ", ")
}

// Registry holds the registered steps in run order.
type Registry struct {
	steps []Step
}

// NewRegistry checks the steps and orders them: every id declared and used
// once, every After id declared (one with no registered step is ignored), no
// cycle. Steps not ordered by After keep the plan's order.
func NewRegistry(steps ...Step) (*Registry, error) {
	byID := map[ID]Step{}
	for _, s := range steps {
		if s == nil {
			return nil, fmt.Errorf("setup: nil step")
		}
		id := s.ID()
		if rank(id) < 0 {
			return nil, fmt.Errorf("setup: step id %q is not declared", id)
		}
		if _, dup := byID[id]; dup {
			return nil, fmt.Errorf("setup: step %q registered twice", id)
		}
		for _, a := range s.After() {
			if rank(a) < 0 {
				return nil, fmt.Errorf("setup: step %q runs after %q, which is not declared", id, a)
			}
			if a == id {
				return nil, fmt.Errorf("setup: step %q runs after itself", id)
			}
		}
		byID[id] = s
	}
	// Kahn's algorithm; the ready set is kept in declared order.
	indeg := map[ID]int{}
	next := map[ID][]ID{}
	for id, s := range byID {
		indeg[id] += 0
		for _, a := range s.After() {
			if _, ok := byID[a]; !ok {
				continue // declared, not registered: ignored
			}
			indeg[id]++
			next[a] = append(next[a], id)
		}
	}
	var ready []ID
	for id, d := range indeg {
		if d == 0 {
			ready = append(ready, id)
		}
	}
	var order []Step
	for len(ready) > 0 {
		sort.Slice(ready, func(i, j int) bool { return rank(ready[i]) < rank(ready[j]) })
		id := ready[0]
		ready = ready[1:]
		order = append(order, byID[id])
		for _, n := range next[id] {
			indeg[n]--
			if indeg[n] == 0 {
				ready = append(ready, n)
			}
		}
	}
	if len(order) != len(byID) {
		var cyc []ID
		for id, d := range indeg {
			if d > 0 {
				cyc = append(cyc, id)
			}
		}
		sort.Slice(cyc, func(i, j int) bool { return rank(cyc[i]) < rank(cyc[j]) })
		return nil, fmt.Errorf("setup: the order of steps %s has a cycle", idList(cyc))
	}
	return &Registry{steps: order}, nil
}

// Steps returns every registered step in run order.
func (r *Registry) Steps() []Step { return append([]Step(nil), r.steps...) }

// Select returns the steps to run, in run order: only the ids in only (when
// not empty), else all but the ids in skip. only and skip together, an
// unknown id, or a declared id without a registered step ("packages" before
// phase 5) is an error (the command refuses with exit code 2). The check step
// runs when selected like any other: with --step it runs only if named.
func (r *Registry) Select(only, skip []ID) ([]Step, error) {
	if len(only) > 0 && len(skip) > 0 {
		return nil, fmt.Errorf("--step and --skip cannot be used together")
	}
	registered := map[ID]bool{}
	for _, s := range r.steps {
		registered[s.ID()] = true
	}
	check := func(ids []ID) (map[ID]bool, error) {
		m := map[ID]bool{}
		for _, id := range ids {
			if rank(id) < 0 {
				return nil, fmt.Errorf("unknown step %q (steps: %s)", id, idList(declared))
			}
			if !registered[id] {
				return nil, fmt.Errorf("step %q is not available in this version of envmgr", id)
			}
			m[id] = true
		}
		return m, nil
	}
	onlySet, err := check(only)
	if err != nil {
		return nil, err
	}
	skipSet, err := check(skip)
	if err != nil {
		return nil, err
	}
	var out []Step
	for _, s := range r.steps {
		if len(onlySet) > 0 && !onlySet[s.ID()] {
			continue
		}
		if skipSet[s.ID()] {
			continue
		}
		out = append(out, s)
	}
	return out, nil
}
