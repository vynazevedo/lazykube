package appdiag

import "github.com/vynazevedo/lazykube/internal/netpath"

func Sanitize(s string) string { return safe(s) }

func StepState(s netpath.Status) State { return routeState(s) }

func WorstCoverage(cs ...Coverage) Coverage { return worst(cs...) }

func (s *Selector) Matches(labels map[string]string) (matched, known bool) {
	return s.matches(labels)
}
