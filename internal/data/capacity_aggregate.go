package data

import (
	"cmp"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"time"
)

const capacityStaleFloor = 30 * time.Second

const capacityClockSkew = 2 * time.Second

type RatioState string

const (
	RatioComplete    RatioState = "completo"
	RatioLowerBound  RatioState = "limite inferior"
	RatioUnavailable RatioState = "indisponivel"
)

type Ratio struct {
	State   RatioState
	Percent float64
	Global  bool
}

func (r Ratio) Text() string {
	switch r.State {
	case RatioComplete:
		return strconv.FormatFloat(r.Percent, 'f', 0, 64) + "%"
	case RatioLowerBound:
		return ">=" + strconv.FormatFloat(r.Percent, 'f', 0, 64) + "%"
	}
	return "--"
}

type LimitTotal struct {
	Reading
	Complete bool
	NoLimit  int
}

func (l LimitTotal) Text(res CapacityResource) string {
	if l.State != ReadingMeasured || l.Complete {
		return l.Reading.Text(res)
	}
	return fmt.Sprintf("limits conhecidos >=%s; %d sem limite", FormatAmount(res, l.Value), l.NoLimit)
}

type ResourceTotals struct {
	Usage       Reading
	Requests    Reading
	Limits      LimitTotal
	Allocatable Reading
	NoRequest   int
	UsageOfA    Ratio
	RequestsOfA Ratio
	LimitsOfA   Ratio
}

type NodeView struct {
	UID             string
	Name            string
	Ready           NodeCondition
	Pressure        []string
	PressureUnknown []string
	Cordoned        bool
	Taints          []NodeTaint
	Pods            int
	PodsCapacity    Amount
	Totals          [2]ResourceTotals
	FreshnessKnown  bool
}

type NamespaceView struct {
	Name        string
	Pods        int
	Unscheduled int
	Totals      [2]ResourceTotals
}

type CapacityView struct {
	Global                bool
	Filter                []string
	Nodes                 []NodeView
	Namespaces            []NamespaceView
	Cluster               [2]ResourceTotals
	AdditionalAllocatable [2]Reading
	UnscheduledPods       int
	UnscheduledRequests   [2]Reading
	OrphanPods            int
	RejectedSamples       int
	DuplicateEntities     int
	ConflictingEntities   int
	FutureSamples         int
	AmbiguousPods         int
	PodsComplete          bool
}

type readingSum struct {
	value             int64
	observed, total   int
	overflow          bool
	stale, collecting int
	denied, notServed int
	freshnessUnknown  bool
}

func (s *readingSum) add(r Reading) {
	s.total++
	switch r.State {
	case ReadingMeasured:
		v, ok := addChecked(s.value, r.Value)
		s.value, s.overflow = v, s.overflow || !ok
		s.observed++
		s.freshnessUnknown = s.freshnessUnknown || !r.FreshnessKnown
	case ReadingStale:
		s.stale++
	case ReadingCollecting:
		s.collecting++
	case ReadingDenied:
		s.denied++
	case ReadingNotServed:
		s.notServed++
	}
}

func (s readingSum) reading() Reading {
	switch {
	case s.overflow || s.total == 0:
		return Reading{State: ReadingUnknown}
	case s.observed == s.total:
		return Reading{State: ReadingMeasured, Value: s.value, Observed: s.observed, Total: s.total, FreshnessKnown: !s.freshnessUnknown}
	case s.denied == s.total:
		return Reading{State: ReadingDenied, Total: s.total}
	case s.notServed == s.total:
		return Reading{State: ReadingNotServed, Total: s.total}
	case s.collecting > 0:
		return Reading{State: ReadingCollecting, Value: s.value, Observed: s.observed, Total: s.total}
	case s.observed > 0 || s.stale > 0:
		return Reading{State: ReadingPartial, Value: s.value, Observed: s.observed, Total: s.total}
	}
	return Reading{State: ReadingUnknown, Total: s.total}
}

func staleAfter(window time.Duration) time.Duration {
	return max(capacityStaleFloor, 2*window)
}

func channelReading(ch MetricsChannel) (Reading, bool) {
	switch ch.State {
	case ChannelDenied:
		return Reading{State: ReadingDenied}, true
	case ChannelNotServed:
		return Reading{State: ReadingNotServed}, true
	case ChannelUnknown, "":
		return Reading{State: ReadingUnknown}, true
	}
	return Reading{}, false
}

func sampleReading(value int64, ts, created time.Time, window time.Duration, now time.Time) (Reading, bool) {
	if !ts.IsZero() && !created.IsZero() && ts.Before(created) {
		return Reading{State: ReadingUnknown}, false
	}
	if value < 0 {
		return Reading{State: ReadingUnknown}, false
	}
	if ts.IsZero() {
		return Reading{State: ReadingMeasured, Value: value}, true
	}
	skew := max(0, ts.Sub(now))
	if skew > capacityClockSkew {
		return Reading{State: ReadingUnknown, Skew: skew}, true
	}
	age := max(0, now.Sub(ts))
	if age > staleAfter(window) {
		return Reading{State: ReadingStale, Value: value, Age: age, FreshnessKnown: true, Skew: skew}, true
	}
	return Reading{State: ReadingMeasured, Value: value, Age: age, FreshnessKnown: true, Skew: skew}, true
}

func nodeUsage(n NodeCapacity, ch MetricsChannel, now time.Time, res CapacityResource) (Reading, bool) {
	if r, done := channelReading(ch); done {
		return r, true
	}
	if n.Usage == nil {
		if ch.State == ChannelCollecting {
			return Reading{State: ReadingCollecting, Total: 1}, true
		}
		return Reading{State: ReadingUnknown}, true
	}
	a := n.Usage.Usage.Get(res)
	if !a.Known {
		return Reading{State: ReadingUnknown}, true
	}
	return sampleReading(a.Value, n.Usage.Timestamp, n.CreatedAt, n.Usage.Window, now)
}

func podUsage(p PodCapacity, ch MetricsChannel, now time.Time, res CapacityResource) (Reading, bool) {
	if r, done := channelReading(ch); done {
		return r, true
	}
	if p.Usage == nil {
		if ch.State == ChannelCollecting {
			return Reading{State: ReadingCollecting, Total: 1}, true
		}
		return Reading{State: ReadingUnknown}, true
	}
	seen := make(map[string]bool, len(p.Usage.Containers))
	var sum int64
	for _, c := range p.Usage.Containers {
		a := c.Usage.Get(res)
		if seen[c.Name] || (a.Known && a.Value < 0) {
			return Reading{State: ReadingUnknown}, false
		}
		if !a.Known {
			return Reading{State: ReadingUnknown}, true
		}
		seen[c.Name] = true
		var ok bool
		if sum, ok = addChecked(sum, a.Value); !ok {
			return Reading{State: ReadingUnknown}, true
		}
	}
	if len(seen) == 0 {
		return Reading{State: ReadingUnknown}, true
	}
	r, valid := sampleReading(sum, p.Usage.Timestamp, p.CreatedAt, p.Usage.Window, now)
	if !valid || r.State != ReadingMeasured {
		return r, valid
	}
	expected, observed := 0, 0
	for _, c := range p.Containers {
		if c.Kind == ContainerApp || c.Kind == ContainerSidecar {
			expected++
			if seen[c.Name] {
				observed++
			}
		}
	}
	if !p.SpecKnown || expected == 0 || observed < expected {
		total := expected
		if !p.SpecKnown {
			total = 0
		}
		return Reading{State: ReadingPartial, Value: sum, Observed: observed, Total: total, Age: r.Age, FreshnessKnown: r.FreshnessKnown}, true
	}
	return r, true
}

type reserveSum struct {
	requests, limits    readingSum
	limitsIncomplete    int
	noRequest, resizing int
}

func (r *reserveSum) unknown() {
	r.requests.add(Reading{State: ReadingUnknown})
	r.limits.add(Reading{State: ReadingUnknown})
}

func reconcile[T any](items []T, uid func(T) string) (kept []T, conflicts [][]T, duplicates int) {
	groups := map[string][]T{}
	var order []string
	var anonymous [][]T
	for _, item := range items {
		id := uid(item)
		if id == "" {
			anonymous = append(anonymous, []T{item})
			continue
		}
		if _, ok := groups[id]; !ok {
			order = append(order, id)
		}
		groups[id] = append(groups[id], item)
	}
	slices.Sort(order)
	for _, id := range order {
		copies := groups[id]
		same := true
		for _, c := range copies[1:] {
			same = same && reflect.DeepEqual(c, copies[0])
		}
		if !same {
			conflicts = append(conflicts, copies)
			continue
		}
		duplicates += len(copies) - 1
		kept = append(kept, copies[0])
	}
	return kept, append(conflicts, anonymous...), duplicates
}

func knownNodes(in []NodeCapacity) []NodeCapacity {
	out := make([]NodeCapacity, len(in))
	for i, n := range in {
		n.Allocatable, n.PodsCapacity = n.Allocatable.known(), n.PodsCapacity.known()
		n.Taints = slices.Clone(n.Taints)
		if n.Usage != nil {
			u := *n.Usage
			u.Usage = u.Usage.known()
			n.Usage = &u
		}
		out[i] = n
	}
	return out
}

func knownPods(in []PodCapacity) []PodCapacity {
	out := make([]PodCapacity, len(in))
	for i, p := range in {
		p.Overhead, p.PodRequests, p.PodLimits = p.Overhead.known(), p.PodRequests.known(), p.PodLimits.known()
		p.Containers = slices.Clone(p.Containers)
		for j := range p.Containers {
			p.Containers[j].Requests, p.Containers[j].Limits = p.Containers[j].Requests.known(), p.Containers[j].Limits.known()
		}
		if p.Owner != nil {
			o := *p.Owner
			p.Owner = &o
		}
		if p.Usage != nil {
			u := *p.Usage
			u.Containers = slices.Clone(u.Containers)
			for j := range u.Containers {
				u.Containers[j].Usage = u.Containers[j].Usage.known()
			}
			p.Usage = &u
		}
		out[i] = p
	}
	return out
}

func distinct[T any](items []T, key func(T) string) []string {
	var out []string
	for _, item := range items {
		if k := key(item); !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

func (r *reserveSum) add(res CapacityResource, p PodReservation) {
	req, lim := p.Request[res], p.Limit[res]
	switch {
	case !req.Known:
		r.requests.add(Reading{State: ReadingUnknown})
	case req.ResizePending:
		r.resizing++
		r.requests.add(Reading{State: ReadingStale})
	default:
		r.requests.add(Reading{State: ReadingMeasured, Value: req.Value, FreshnessKnown: true})
	}
	if req.Known && !req.Declared {
		r.noRequest++
	}
	if !lim.Known || lim.ResizePending {
		r.limits.add(Reading{State: ReadingUnknown})
		return
	}
	r.limits.add(Reading{State: ReadingMeasured, Value: lim.Value, FreshnessKnown: true})
	if !lim.Complete {
		r.limitsIncomplete++
	}
}

func (r reserveSum) totals(inventory Coverage, now time.Time) (Reading, LimitTotal, int) {
	req := r.requests.reading()
	if r.requests.total == 0 {
		req = Reading{State: ReadingMeasured, FreshnessKnown: true}
	}
	lim := LimitTotal{Reading: r.limits.reading(), Complete: r.limitsIncomplete == 0, NoLimit: r.limitsIncomplete}
	if r.limits.total == 0 {
		lim = LimitTotal{Reading: Reading{State: ReadingMeasured, FreshnessKnown: true}, Complete: true}
	}
	req = withInventory(req, inventory, now)
	lim.Reading = withInventory(lim.Reading, inventory, now)
	return req, lim, r.noRequest
}

func withInventory(r Reading, c Coverage, now time.Time) Reading {
	if c.State == CoverageComplete {
		return r
	}
	if c.State == CoverageDenied {
		return Reading{State: ReadingDenied, Total: c.Total}
	}
	if r.State != ReadingMeasured && r.State != ReadingPartial {
		return r
	}
	out := Reading{Value: r.Value, Observed: c.Evaluated, Total: c.Total, FreshnessKnown: r.FreshnessKnown}
	switch c.State {
	case CoverageCollecting:
		out.State = ReadingCollecting
	case CoveragePartial:
		out.State = ReadingPartial
	case CoverageStale:
		out.State, out.Age = ReadingStale, max(0, now.Sub(c.ObservedAt))
	default:
		return Reading{State: ReadingUnknown, Total: c.Total}
	}
	return out
}

func nodeObject(r Reading, c Coverage, now time.Time) Reading {
	switch c.State {
	case CoverageComplete, CoveragePartial, CoverageCollecting:
		return r
	}
	out := withInventory(r, c, now)
	out.Observed, out.Total = r.Observed, r.Total
	if out.State != ReadingStale {
		out.Value, out.Observed = 0, 0
	}
	return out
}

func ratio(num Reading, complete bool, den Reading, global bool) Ratio {
	if num.State != ReadingMeasured || den.State != ReadingMeasured || den.Value <= 0 {
		return Ratio{State: RatioUnavailable, Global: global}
	}
	p := 100 * float64(num.Value) / float64(den.Value)
	if !complete {
		return Ratio{State: RatioLowerBound, Percent: p, Global: global}
	}
	return Ratio{State: RatioComplete, Percent: p, Global: global}
}

func (t *ResourceTotals) finish(global bool) {
	t.UsageOfA = ratio(t.Usage, true, t.Allocatable, true)
	t.RequestsOfA = ratio(t.Requests, true, t.Allocatable, global)
	t.LimitsOfA = ratio(t.Limits.Reading, t.Limits.Complete, t.Allocatable, global)
}

func inFilter(filter []string, namespace string) bool {
	return len(filter) == 0 || slices.Contains(filter, namespace)
}

func AggregateCapacity(s CapacitySnapshot, filter []string, now time.Time) CapacityView {
	v := CapacityView{
		Filter: slices.Clone(filter),
		Global: s.Scope.AllNamespaces && s.PodInventory.State == CoverageComplete && len(filter) == 0,
	}
	podsComplete := s.PodInventory.State == CoverageComplete
	v.PodsComplete = podsComplete
	nodes, nodeConflicts, nodeDuplicates := reconcile(knownNodes(s.Nodes), func(n NodeCapacity) string { return n.UID })
	pods, podConflicts, podDuplicates := reconcile(knownPods(s.Pods), func(p PodCapacity) string { return p.UID })
	v.DuplicateEntities = nodeDuplicates + podDuplicates
	v.ConflictingEntities = len(nodeConflicts) + len(podConflicts)
	byName := map[string]int{}
	ambiguous := map[string]bool{}
	slices.SortFunc(nodes, func(a, b NodeCapacity) int {
		if c := cmp.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		return cmp.Compare(a.UID, b.UID)
	})
	for i, n := range nodes {
		if _, ok := byName[n.Name]; ok {
			ambiguous[n.Name] = true
		}
		byName[n.Name] = i
	}
	nodeReserve := make([][2]reserveSum, len(nodes))
	nodePods := make([]int, len(nodes))
	var clusterReserve, unscheduled [2]reserveSum
	nsReserve := map[string]*[2]reserveSum{}
	nsUsage := map[string]*[2]readingSum{}
	nsPods, nsPending := map[string]int{}, map[string]int{}
	for _, copies := range podConflicts {
		live := slices.DeleteFunc(slices.Clone(copies), func(p PodCapacity) bool { return p.Terminal() || !inFilter(filter, p.Namespace) })
		if len(live) == 0 {
			continue
		}
		for _, res := range CapacityResources {
			clusterReserve[res].unknown()
		}
		for _, ns := range distinct(live, func(p PodCapacity) string { return p.Namespace }) {
			if nsReserve[ns] == nil {
				nsReserve[ns], nsUsage[ns] = &[2]reserveSum{}, &[2]readingSum{}
			}
			for _, res := range CapacityResources {
				nsReserve[ns][res].unknown()
				nsUsage[ns][res].add(Reading{State: ReadingUnknown})
			}
		}
		for _, node := range distinct(live, func(p PodCapacity) string { return p.NodeName }) {
			i, ok := byName[node]
			for _, res := range CapacityResources {
				switch {
				case node == "":
					unscheduled[res].unknown()
				case ok:
					nodeReserve[i][res].unknown()
				}
			}
		}
	}
	for _, p := range pods {
		if p.Terminal() || !inFilter(filter, p.Namespace) {
			continue
		}
		r := p.Reservation()
		if nsReserve[p.Namespace] == nil {
			nsReserve[p.Namespace], nsUsage[p.Namespace] = &[2]reserveSum{}, &[2]readingSum{}
		}
		rejected, future := false, false
		for _, res := range CapacityResources {
			u, valid := podUsage(p, s.PodMetrics, now, res)
			rejected = rejected || !valid
			future = future || u.Skew > capacityClockSkew
			nsUsage[p.Namespace][res].add(u)
		}
		if rejected {
			v.RejectedSamples++
		}
		if future {
			v.FutureSamples++
		}
		if p.NodeName == "" {
			v.UnscheduledPods++
			nsPending[p.Namespace]++
			for _, res := range CapacityResources {
				unscheduled[res].add(res, r)
			}
			continue
		}
		nsPods[p.Namespace]++
		i, ok := byName[p.NodeName]
		switch {
		case ambiguous[p.NodeName]:
			ok = false
			v.AmbiguousPods++
		case !ok:
			v.OrphanPods++
		default:
			nodePods[i]++
		}
		for _, res := range CapacityResources {
			nsReserve[p.Namespace][res].add(res, r)
			clusterReserve[res].add(res, r)
			if ok {
				nodeReserve[i][res].add(res, r)
			}
		}
	}
	var clusterUsage, clusterAlloc, additional [2]readingSum
	for range nodeConflicts {
		for _, res := range CapacityResources {
			clusterUsage[res].add(Reading{State: ReadingUnknown})
			clusterAlloc[res].add(Reading{State: ReadingUnknown})
			additional[res].add(Reading{State: ReadingUnknown})
		}
	}
	nodeRejected, nodeFuture := map[string]bool{}, map[string]bool{}
	for i, n := range nodes {
		nv := NodeView{UID: n.UID, Name: n.Name, Ready: n.Ready, Cordoned: n.Unschedulable, Taints: slices.Clone(n.Taints), Pods: nodePods[i], PodsCapacity: n.PodsCapacity, FreshnessKnown: true}
		if !nv.PodsCapacity.Known || nv.PodsCapacity.Value < 0 {
			nv.PodsCapacity = Amount{}
		}
		for name, c := range map[string]NodeCondition{"Memory": n.MemoryPressure, "Disk": n.DiskPressure, "PID": n.PIDPressure} {
			switch c {
			case NodeConditionTrue:
				nv.Pressure = append(nv.Pressure, name)
			case NodeConditionFalse:
			default:
				nv.PressureUnknown = append(nv.PressureUnknown, name)
			}
		}
		slices.Sort(nv.Pressure)
		slices.Sort(nv.PressureUnknown)
		if ambiguous[n.Name] {
			for _, res := range CapacityResources {
				nodeReserve[i][res].unknown()
			}
		}
		for _, res := range CapacityResources {
			t := &nv.Totals[res]
			u, valid := nodeUsage(n, s.NodeMetrics, now, res)
			if !valid {
				nodeRejected[n.UID] = true
			}
			if u.Skew > capacityClockSkew {
				nodeFuture[n.UID] = true
			}
			if ambiguous[n.Name] {
				u = Reading{State: ReadingUnknown}
			}
			t.Usage = u
			nv.FreshnessKnown = nv.FreshnessKnown && (u.State != ReadingMeasured || u.FreshnessKnown)
			alloc := Reading{State: ReadingUnknown, Total: 1}
			if a := n.Allocatable.Get(res); a.Known && a.Value >= 0 {
				alloc = Reading{State: ReadingMeasured, Value: a.Value, Observed: 1, Total: 1, FreshnessKnown: true}
			}
			t.Allocatable = nodeObject(alloc, s.NodeInventory, now)
			t.Requests, t.Limits, t.NoRequest = nodeReserve[i][res].totals(s.PodInventory, now)
			t.finish(v.Global)
			if ambiguous[n.Name] {
				clusterUsage[res].add(Reading{State: ReadingUnknown})
				clusterAlloc[res].add(Reading{State: ReadingUnknown})
				additional[res].add(Reading{State: ReadingUnknown})
				continue
			}
			clusterUsage[res].add(t.Usage)
			clusterAlloc[res].add(alloc)
			switch {
			case n.Unschedulable || n.Ready == NodeConditionFalse:
			case n.Ready != NodeConditionTrue:
				additional[res].add(Reading{State: ReadingUnknown})
			default:
				if alloc.State == ReadingMeasured && t.Requests.State == ReadingMeasured && v.Global {
					additional[res].add(Reading{State: ReadingMeasured, Value: max(0, alloc.Value-t.Requests.Value), FreshnessKnown: true})
				} else {
					additional[res].add(Reading{State: ReadingUnknown})
				}
			}
		}
		v.Nodes = append(v.Nodes, nv)
	}
	v.RejectedSamples += len(nodeRejected)
	v.FutureSamples += len(nodeFuture)
	nodesComplete := s.NodeInventory.State == CoverageComplete
	for _, res := range CapacityResources {
		t := &v.Cluster[res]
		t.Usage = clusterUsage[res].reading()
		t.Allocatable = clusterAlloc[res].reading()
		t.Allocatable = withInventory(t.Allocatable, s.NodeInventory, now)
		t.Usage = withInventory(t.Usage, s.NodeInventory, now)
		t.Requests, t.Limits, t.NoRequest = clusterReserve[res].totals(s.PodInventory, now)
		t.finish(v.Global)
		v.AdditionalAllocatable[res] = additional[res].reading()
		if additional[res].total == 0 && nodesComplete {
			v.AdditionalAllocatable[res] = Reading{State: ReadingMeasured, FreshnessKnown: true}
		}
		v.AdditionalAllocatable[res] = withInventory(withInventory(v.AdditionalAllocatable[res], s.NodeInventory, now), s.PodInventory, now)
		if !v.Global && v.AdditionalAllocatable[res].State != ReadingDenied {
			v.AdditionalAllocatable[res] = Reading{State: ReadingUnknown}
		}
		v.UnscheduledRequests[res], _, _ = unscheduled[res].totals(s.PodInventory, now)
	}
	names := make([]string, 0, len(nsReserve))
	for name := range nsReserve {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		nv := NamespaceView{Name: name, Pods: nsPods[name], Unscheduled: nsPending[name]}
		for _, res := range CapacityResources {
			t := &nv.Totals[res]
			t.Usage = withInventory(nsUsage[name][res].reading(), s.PodInventory, now)
			t.Requests, t.Limits, t.NoRequest = nsReserve[name][res].totals(s.PodInventory, now)
			t.Allocatable = Reading{State: ReadingUnknown}
			t.finish(false)
		}
		v.Namespaces = append(v.Namespaces, nv)
	}
	return v
}
