package model

import (
	"maps"
	"slices"
)

// maxReplacedHops is the number of replacements one hop of Circle follows at once (SCENARIOS XP-22).
const maxReplacedHops = 64

// WaitGraph is the open waits of all projects: who waits for whom, and who was replaced by whom.
type WaitGraph struct {
	// Waits holds the stored after IDs of every task that is not in a final state and has a wait.
	Waits map[TaskID][]TaskID
	// Replaced holds the replacement of every superseded task, live or archived.
	Replaced map[TaskID]TaskID
}

// WaitChange is a planned change of a WaitGraph: SetWaits or Replace.
type WaitChange interface{ applyTo(g WaitGraph) }

// SetWaits plans that Task waits for After and for nothing else.
type SetWaits struct {
	Task  TaskID
	After []TaskID
}

// Replace plans that Old ends and every wait on it moves to New.
type Replace struct{ Old, New TaskID }

func (c SetWaits) applyTo(g WaitGraph) { g.Waits[c.Task] = slices.Clone(c.After) }

func (c Replace) applyTo(g WaitGraph) {
	delete(g.Waits, c.Old)
	g.Replaced[c.Old] = c.New
}

// With returns a copy of g with changes applied in their order.
func (g WaitGraph) With(changes ...WaitChange) WaitGraph {
	out := WaitGraph{Waits: map[TaskID][]TaskID{}, Replaced: map[TaskID]TaskID{}}
	maps.Copy(out.Waits, g.Waits)
	maps.Copy(out.Replaced, g.Replaced)
	for _, c := range changes {
		c.applyTo(out)
	}
	return out
}

// Circle returns the first circle reachable from the given tasks, as a path that starts and ends with the same task,
// or nil. A circle through a given task comes before one that only lies behind it; a superseded task stands for its
// replacement, and a loop of replacements is a circle (SCENARIOS XP-20 to XP-22a).
func (g WaitGraph) Circle(from ...TaskID) []TaskID {
	var behind []TaskID
	for _, id := range from {
		root, loop := g.resolve(id)
		if loop == nil {
			s := circleSearch{g: g, root: root, seen: map[TaskID]bool{}}
			if c := s.walk(root); c != nil {
				return c
			}
			loop = s.behind
		}
		if behind == nil {
			behind = loop
		}
	}
	return behind
}

// resolve follows the replacements of id for at most maxReplacedHops; loop is the path of a chain that comes back.
func (g WaitGraph) resolve(id TaskID) (end TaskID, loop []TaskID) {
	chain := []TaskID{id}
	for range maxReplacedHops {
		next, ok := g.Replaced[id]
		if !ok {
			break
		}
		if i := slices.Index(chain, next); i >= 0 {
			return "", append(chain[i:], next)
		}
		chain, id = append(chain, next), next
	}
	return id, nil
}

// next returns the tasks id waits for; a superseded task, reached only at the hop limit, leads to its replacement.
func (g WaitGraph) next(id TaskID) []TaskID {
	if by, ok := g.Replaced[id]; ok {
		return []TaskID{by}
	}
	return g.Waits[id]
}

// circleSearch is one depth-first walk from root; behind is the first circle it met that does not contain root.
type circleSearch struct {
	g      WaitGraph
	root   TaskID
	seen   map[TaskID]bool
	path   []TaskID
	behind []TaskID
}

// walk visits id and all it waits for, and returns the path of a circle through root, or nil.
func (s *circleSearch) walk(id TaskID) []TaskID {
	s.seen[id] = true
	s.path = append(s.path, id)
	defer func() { s.path = s.path[:len(s.path)-1] }()
	for _, dep := range s.g.next(id) {
		end, loop := s.g.resolve(dep)
		switch {
		case loop != nil:
			s.note(loop)
		case end == s.root:
			return append(slices.Clone(s.path), end)
		case !s.seen[end]:
			if c := s.walk(end); c != nil {
				return c
			}
		default:
			if i := slices.Index(s.path, end); i >= 0 {
				s.note(append(slices.Clone(s.path[i:]), end))
			}
		}
	}
	return nil
}

// note keeps the first circle behind root.
func (s *circleSearch) note(circle []TaskID) {
	if s.behind == nil {
		s.behind = circle
	}
}
