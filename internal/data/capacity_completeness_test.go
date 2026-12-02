package data

import (
	"math"
	"testing"
	"time"
)

type completenessPoint struct {
	point string
	good  func() bool
	bad   map[string]func() bool
}

func completeFixture() CapacitySnapshot {
	s := specFixture()
	s.Pods[3].Containers = []ContainerResources{app("app", res(0.25, 0.25), res(0.5, 0.5))}
	return s
}

func view(change func(*CapacitySnapshot), filter ...string) CapacityView {
	s := completeFixture()
	if change != nil {
		change(&s)
	}
	return AggregateCapacity(s, filter, capacityNow)
}

func measured(r Reading) bool { return r.State == ReadingMeasured }

func clusterCPU(change func(*CapacitySnapshot)) ResourceTotals {
	return view(change).Cluster[CapacityCPU]
}

func nodeA(v CapacityView) ResourceTotals {
	for _, n := range v.Nodes {
		if n.UID == "node-a-uid" {
			return n.Totals[CapacityCPU]
		}
	}
	return ResourceTotals{}
}

func namespaceApps(v CapacityView) ResourceTotals {
	for _, n := range v.Namespaces {
		if n.Name == "apps" {
			return n.Totals[CapacityCPU]
		}
	}
	return ResourceTotals{}
}

func inventories(get func(CapacityView) Reading, pods bool) map[string]func() bool {
	out := map[string]func() bool{}
	for name, c := range map[string]Coverage{
		"partial":     {State: CoveragePartial, Evaluated: 4, Total: 5},
		"collecting":  {State: CoverageCollecting, Evaluated: 1, Total: 5},
		"stale":       {State: CoverageStale, ObservedAt: capacityNow.Add(-time.Hour)},
		"denied":      {State: CoverageDenied},
		"unavailable": {State: CoverageUnavailable},
	} {
		out["inventory "+name] = func() bool {
			return measured(get(view(func(s *CapacitySnapshot) {
				if pods {
					s.PodInventory = c
				} else {
					s.NodeInventory = c
				}
			})))
		}
	}
	return out
}

func merge(sets ...map[string]func() bool) map[string]func() bool {
	out := map[string]func() bool{}
	for _, s := range sets {
		for k, f := range s {
			out[k] = f
		}
	}
	return out
}

func podLimit(p PodCapacity) bool { return p.Reservation().Limit[CapacityCPU].Complete }

func podRequest(p PodCapacity) bool { return p.Reservation().Request[CapacityCPU].Complete }

func withApp(lim Resources, more ...ContainerResources) PodCapacity {
	return PodCapacity{SpecKnown: true, Containers: append([]ContainerResources{app("a", cpu(100), lim)}, more...)}
}

func TestCapacityEveryCompletePointRejectsIncompleteData(t *testing.T) {
	at := capacityNow.Add(-10 * time.Second)
	sample := func(ts time.Time) (Reading, bool) {
		return sampleReading(cores(1), ts, capacityNow.Add(-time.Hour), 15*time.Second, capacityNow)
	}
	sum := func(rs ...Reading) bool {
		var s readingSum
		for _, r := range rs {
			s.add(r)
		}
		return measured(s.reading())
	}
	ok := Reading{State: ReadingMeasured, Value: 1, FreshnessKnown: true}
	podCPU := func(change func(*PodCapacity), ch ChannelState) bool {
		p := pod("api-a", "apps", "node-a", res(1, 0.5), res(1, 0.5), podUsageAt(0.5, 0.25, at))
		change(&p)
		r, _ := podUsage(p, MetricsChannel{State: ch}, capacityNow, CapacityCPU)
		return measured(r)
	}
	nodeCPU := func(change func(*NodeCapacity), ch ChannelState) bool {
		n := completeFixture().Nodes[1]
		change(&n)
		r, _ := nodeUsage(n, MetricsChannel{State: ch}, capacityNow, CapacityCPU)
		return measured(r)
	}
	noop := func(*CapacitySnapshot) {}
	noFresh := Reading{State: ReadingMeasured, Value: 1}
	freshSum := func(rs ...Reading) bool {
		var s readingSum
		for _, r := range rs {
			s.add(r)
		}
		return s.reading().FreshnessKnown
	}
	partialPodFresh := func(ts time.Time) bool {
		p := pod("api-a", "apps", "node-a", res(1, 0.5), res(1, 0.5), podUsageAt(0.5, 0.25, ts))
		p.Containers = append(p.Containers, app("b", cpu(1), cpu(1)))
		r, _ := podUsage(p, MetricsChannel{State: ChannelServed}, capacityNow, CapacityCPU)
		return r.State == ReadingPartial && r.FreshnessKnown
	}
	noTimestamp := func(s *CapacitySnapshot) { s.Nodes[1].Usage.Timestamp = time.Time{} }
	unknownSpec := func(s *CapacitySnapshot) { s.Pods[1].SpecKnown = false }
	conflict := func(s *CapacitySnapshot) {
		c := s.Pods[1]
		c.Containers = []ContainerResources{app("app", cpu(2000), cpu(3000))}
		s.Pods = append(s.Pods, c)
	}
	noUID := func(s *CapacitySnapshot) { s.Pods[1].UID = "" }
	resize := func(s *CapacitySnapshot) { s.Pods[1].ResizePending = true }
	twin := func(s *CapacitySnapshot) {
		n := s.Nodes[1]
		n.UID = "replacement"
		s.Nodes = append(s.Nodes, n)
	}
	nodeConflict := func(s *CapacitySnapshot) {
		n := s.Nodes[1]
		n.Allocatable = res(64, 128)
		s.Nodes = append(s.Nodes, n)
	}
	limitless := func(lim Resources) func(*CapacitySnapshot) {
		return func(s *CapacitySnapshot) { s.Pods[1].Containers[0].Limits = lim }
	}
	cordonAll := func(s *CapacitySnapshot) { s.Nodes[1].Unschedulable = true }
	noPods := func(s *CapacitySnapshot) { s.Pods = nil }

	points := []completenessPoint{
		{"capacity_pod.go effective: limit pod-level Complete", func() bool { return podLimit(PodCapacity{SpecKnown: true, PodLimits: cpu(2000)}) }, map[string]func() bool{
			"resize pending":       func() bool { return podLimit(PodCapacity{SpecKnown: true, PodLimits: cpu(2000), ResizePending: true}) },
			"zero pod-level limit": func() bool { return podLimit(PodCapacity{SpecKnown: true, PodLimits: cpu(0)}) },
			"negative pod-level":   func() bool { return podLimit(PodCapacity{SpecKnown: true, PodLimits: Resources{CPU: AmountOf(-1)}}) },
			"overflow with overhead": func() bool {
				return podLimit(PodCapacity{SpecKnown: true, PodLimits: Resources{CPU: AmountOf(math.MaxInt64)}, Overhead: cpu(1)})
			},
			"unknown spec": func() bool { return podLimit(PodCapacity{PodLimits: cpu(2000)}) },
		}},
		{"capacity_pod.go effective: request pod-level Complete", func() bool { return podRequest(PodCapacity{SpecKnown: true, PodRequests: cpu(2000)}) }, map[string]func() bool{
			"resize pending": func() bool {
				return podRequest(PodCapacity{SpecKnown: true, PodRequests: cpu(2000), ResizePending: true})
			},
			"negative": func() bool {
				return podRequest(PodCapacity{SpecKnown: true, PodRequests: Resources{CPU: AmountOf(-1)}})
			},
			"negative overhead": func() bool {
				return podRequest(PodCapacity{SpecKnown: true, PodRequests: cpu(1), Overhead: Resources{CPU: AmountOf(-1)}})
			},
			"unknown spec": func() bool { return podRequest(PodCapacity{PodRequests: cpu(2000)}) },
		}},
		{"capacity_pod.go effective: limit by container Complete", func() bool { return podLimit(withApp(cpu(500))) }, map[string]func() bool{
			"missing limit":    func() bool { return podLimit(withApp(cpu(500), app("b", cpu(1), Resources{}))) },
			"zero limit":       func() bool { return podLimit(withApp(cpu(500), app("b", cpu(1), cpu(0)))) },
			"zero init limit":  func() bool { return podLimit(withApp(cpu(500), initC("i", cpu(1), cpu(0)))) },
			"missing sidecar":  func() bool { return podLimit(withApp(cpu(500), sidecar("s", cpu(1), Resources{}))) },
			"only zero limits": func() bool { return podLimit(withApp(cpu(0))) },
			"negative limit":   func() bool { return podLimit(withApp(Resources{CPU: AmountOf(-1)})) },
			"overflow": func() bool {
				return podLimit(withApp(Resources{CPU: AmountOf(math.MaxInt64)}, app("b", cpu(1), cpu(1))))
			},
			"negative overhead": func() bool { p := withApp(cpu(500)); p.Overhead = Resources{CPU: AmountOf(-1)}; return podLimit(p) },
			"resize pending":    func() bool { p := withApp(cpu(500)); p.ResizePending = true; return podLimit(p) },
			"unknown spec":      func() bool { p := withApp(cpu(500)); p.SpecKnown = false; return podLimit(p) },
		}},
		{"capacity_pod.go effective: request by container Complete", func() bool { return podRequest(withApp(cpu(500))) }, map[string]func() bool{
			"negative request": func() bool {
				return podRequest(PodCapacity{SpecKnown: true, Containers: []ContainerResources{app("a", Resources{CPU: AmountOf(-1)}, Resources{})}})
			},
			"overflow": func() bool {
				return podRequest(withApp(cpu(1), app("b", Resources{CPU: AmountOf(math.MaxInt64)}, Resources{})))
			},
			"resize pending": func() bool { p := withApp(cpu(500)); p.ResizePending = true; return podRequest(p) },
			"unknown spec":   func() bool { p := withApp(cpu(500)); p.SpecKnown = false; return podRequest(p) },
		}},
		{"capacity_aggregate.go readingSum.reading: medido", func() bool { return sum(ok, ok) }, map[string]func() bool{
			"one unknown":    func() bool { return sum(ok, Reading{State: ReadingUnknown}) },
			"one stale":      func() bool { return sum(ok, Reading{State: ReadingStale, Value: 1}) },
			"one collecting": func() bool { return sum(ok, Reading{State: ReadingCollecting}) },
			"one denied":     func() bool { return sum(ok, Reading{State: ReadingDenied}) },
			"one not served": func() bool { return sum(ok, Reading{State: ReadingNotServed}) },
			"one partial":    func() bool { return sum(ok, Reading{State: ReadingPartial, Value: 1}) },
			"overflow":       func() bool { return sum(Reading{State: ReadingMeasured, Value: math.MaxInt64}, ok) },
			"empty":          func() bool { return sum() },
		}},
		{"capacity_aggregate.go sampleReading: medido com atualidade", func() bool { r, _ := sample(at); return measured(r) && r.FreshnessKnown }, map[string]func() bool{
			"no timestamp":     func() bool { r, _ := sample(time.Time{}); return measured(r) && r.FreshnessKnown },
			"a day ahead":      func() bool { r, _ := sample(capacityNow.Add(24 * time.Hour)); return measured(r) },
			"beyond tolerance": func() bool { r, _ := sample(capacityNow.Add(capacityClockSkew + time.Millisecond)); return measured(r) },
			"stale":            func() bool { r, _ := sample(capacityNow.Add(-time.Minute)); return measured(r) },
			"before creation":  func() bool { r, _ := sample(capacityNow.Add(-2 * time.Hour)); return measured(r) },
			"negative":         func() bool { r, _ := sampleReading(-1, at, time.Time{}, 0, capacityNow); return measured(r) },
		}},
		{"capacity_aggregate.go nodeUsage: medido", func() bool { return nodeCPU(func(*NodeCapacity) {}, ChannelServed) }, map[string]func() bool{
			"channel denied":     func() bool { return nodeCPU(func(*NodeCapacity) {}, ChannelDenied) },
			"channel not served": func() bool { return nodeCPU(func(*NodeCapacity) {}, ChannelNotServed) },
			"channel unknown":    func() bool { return nodeCPU(func(*NodeCapacity) {}, ChannelUnknown) },
			"collecting":         func() bool { return nodeCPU(func(n *NodeCapacity) { n.Usage = nil }, ChannelCollecting) },
			"no sample":          func() bool { return nodeCPU(func(n *NodeCapacity) { n.Usage = nil }, ChannelServed) },
			"unknown amount":     func() bool { return nodeCPU(func(n *NodeCapacity) { n.Usage.Usage.CPU = Amount{} }, ChannelServed) },
			"ambiguous name":     func() bool { return measured(nodeA(view(twin)).Usage) },
		}},
		{"capacity_aggregate.go podUsage: medido", func() bool { return podCPU(func(*PodCapacity) {}, ChannelServed) }, map[string]func() bool{
			"missing container": func() bool {
				return podCPU(func(p *PodCapacity) { p.Containers = append(p.Containers, app("b", cpu(1), cpu(1))) }, ChannelServed)
			},
			"missing sidecar": func() bool {
				return podCPU(func(p *PodCapacity) { p.Containers = append(p.Containers, sidecar("s", cpu(1), cpu(1))) }, ChannelServed)
			},
			"duplicate container": func() bool {
				return podCPU(func(p *PodCapacity) { p.Usage.Containers = append(p.Usage.Containers, p.Usage.Containers[0]) }, ChannelServed)
			},
			"unexpected only": func() bool {
				return podCPU(func(p *PodCapacity) { p.Usage.Containers[0].Name = "debug" }, ChannelServed)
			},
			"unknown spec": func() bool { return podCPU(func(p *PodCapacity) { p.SpecKnown = false }, ChannelServed) },
			"unknown amount": func() bool {
				return podCPU(func(p *PodCapacity) { p.Usage.Containers[0].Usage.CPU = Amount{} }, ChannelServed)
			},
			"negative": func() bool {
				return podCPU(func(p *PodCapacity) { p.Usage.Containers[0].Usage.CPU = AmountOf(-1) }, ChannelServed)
			},
			"no sample": func() bool { return podCPU(func(p *PodCapacity) { p.Usage = nil }, ChannelServed) },
			"future": func() bool {
				return podCPU(func(p *PodCapacity) { p.Usage.Timestamp = capacityNow.Add(time.Hour) }, ChannelServed)
			},
			"channel denied": func() bool { return podCPU(func(*PodCapacity) {}, ChannelDenied) },
		}},
		{"capacity_aggregate.go reserveSum.add e totals: requests medidos", func() bool { return measured(clusterCPU(noop).Requests) }, merge(map[string]func() bool{
			"unknown spec":   func() bool { return measured(clusterCPU(unknownSpec).Requests) },
			"resize pending": func() bool { return measured(clusterCPU(resize).Requests) },
			"conflict":       func() bool { return measured(clusterCPU(conflict).Requests) },
			"no UID":         func() bool { return measured(clusterCPU(noUID).Requests) },
		}, inventories(func(v CapacityView) Reading { return v.Cluster[CapacityCPU].Requests }, true))},
		{"capacity_aggregate.go reserveSum.totals: LimitTotal.Complete", func() bool { l := clusterCPU(noop).Limits; return measured(l.Reading) && l.Complete }, map[string]func() bool{
			"missing limit":  func() bool { l := clusterCPU(limitless(Resources{})).Limits; return measured(l.Reading) && l.Complete },
			"zero limit":     func() bool { l := clusterCPU(limitless(cpu(0))).Limits; return measured(l.Reading) && l.Complete },
			"unknown spec":   func() bool { l := clusterCPU(unknownSpec).Limits; return measured(l.Reading) && l.Complete },
			"resize pending": func() bool { l := clusterCPU(resize).Limits; return measured(l.Reading) && l.Complete },
			"conflict":       func() bool { l := clusterCPU(conflict).Limits; return measured(l.Reading) && l.Complete },
		}},
		{"capacity_aggregate.go reserveSum.totals: zero medido sem pods", func() bool { return measured(clusterCPU(noPods).Requests) }, inventories(func(v CapacityView) Reading { return v.Cluster[CapacityCPU].Requests }, true)},
		{"capacity_aggregate.go ratio: completo", func() bool { return clusterCPU(noop).RequestsOfA.State == RatioComplete }, map[string]func() bool{
			"zero allocatable": func() bool {
				return clusterCPU(func(s *CapacitySnapshot) { s.Nodes[0].Allocatable, s.Nodes[1].Allocatable = res(0, 0), res(0, 0) }).RequestsOfA.State == RatioComplete
			},
			"unknown allocatable": func() bool {
				return clusterCPU(func(s *CapacitySnapshot) { s.Nodes[0].Allocatable = Resources{} }).RequestsOfA.State == RatioComplete
			},
			"partial requests":  func() bool { return clusterCPU(unknownSpec).RequestsOfA.State == RatioComplete },
			"incomplete limits": func() bool { return clusterCPU(limitless(cpu(0))).LimitsOfA.State == RatioComplete },
			"unknown usage": func() bool {
				return clusterCPU(func(s *CapacitySnapshot) { s.Nodes[0].Usage = nil }).UsageOfA.State == RatioComplete
			},
		}},
		{"capacity_aggregate.go AggregateCapacity: Global", func() bool { return view(nil).Global }, map[string]func() bool{
			"one namespace scope": func() bool {
				return view(func(s *CapacitySnapshot) { s.Scope = CapacityScope{Namespaces: []string{"apps"}} }).Global
			},
			"filter":            func() bool { return view(nil, "apps").Global },
			"partial inventory": func() bool { return view(func(s *CapacitySnapshot) { s.PodInventory.State = CoveragePartial }).Global },
		}},
		{"capacity_aggregate.go AggregateCapacity: PodsComplete", func() bool { return view(nil).PodsComplete }, map[string]func() bool{
			"partial inventory": func() bool {
				return view(func(s *CapacitySnapshot) { s.PodInventory.State = CoveragePartial }).PodsComplete
			},
			"denied inventory": func() bool {
				return view(func(s *CapacitySnapshot) { s.PodInventory.State = CoverageDenied }).PodsComplete
			},
		}},
		{"capacity_aggregate.go readingSum.reading: FreshnessKnown", func() bool { return freshSum(ok, ok) }, map[string]func() bool{
			"one without timestamp":  func() bool { return freshSum(ok, Reading{State: ReadingMeasured, Value: 1}) },
			"only without timestamp": func() bool { return freshSum(Reading{State: ReadingMeasured, Value: 1}) },
		}},
		{"capacity_aggregate.go withInventory: FreshnessKnown", func() bool { return withInventory(ok, Coverage{State: CoveragePartial}, capacityNow).FreshnessKnown }, map[string]func() bool{
			"partial without timestamp": func() bool {
				return withInventory(noFresh, Coverage{State: CoveragePartial}, capacityNow).FreshnessKnown
			},
			"collecting without timestamp": func() bool {
				return withInventory(noFresh, Coverage{State: CoverageCollecting}, capacityNow).FreshnessKnown
			},
			"stale without timestamp": func() bool { return withInventory(noFresh, Coverage{State: CoverageStale}, capacityNow).FreshnessKnown },
		}},
		{"capacity_aggregate.go podUsage parcial: FreshnessKnown", func() bool { return partialPodFresh(at) }, map[string]func() bool{
			"without timestamp": func() bool { return partialPodFresh(time.Time{}) },
		}},
		{"capacity_aggregate.go uso do cluster: FreshnessKnown", func() bool { return clusterCPU(noop).Usage.FreshnessKnown }, map[string]func() bool{
			"node without timestamp": func() bool { return clusterCPU(noTimestamp).Usage.FreshnessKnown },
			"node without timestamp, partial": func() bool {
				return clusterCPU(func(s *CapacitySnapshot) { noTimestamp(s); s.NodeInventory.State = CoveragePartial }).Usage.FreshnessKnown
			},
			"node without timestamp, all nodes": func() bool {
				return clusterCPU(func(s *CapacitySnapshot) { noTimestamp(s); s.Nodes[0].Usage.Timestamp = time.Time{} }).Usage.FreshnessKnown
			},
		}},
		{"capacity_aggregate.go uso do namespace: FreshnessKnown", func() bool { return namespaceApps(view(nil)).Usage.FreshnessKnown }, map[string]func() bool{
			"pod without timestamp": func() bool {
				return namespaceApps(view(func(s *CapacitySnapshot) { s.Pods[1].Usage.Timestamp = time.Time{} })).Usage.FreshnessKnown
			},
			"pod without timestamp, partial": func() bool {
				return namespaceApps(view(func(s *CapacitySnapshot) {
					s.Pods[1].Usage.Timestamp = time.Time{}
					s.PodInventory.State = CoveragePartial
				})).Usage.FreshnessKnown
			},
		}},
		{"capacity_aggregate.go reserveSum.totals: LimitTotal.Complete isolado", func() bool { return clusterCPU(noop).Limits.Complete }, map[string]func() bool{
			"missing limit":       func() bool { return clusterCPU(limitless(Resources{})).Limits.Complete },
			"zero limit":          func() bool { return clusterCPU(limitless(cpu(0))).Limits.Complete },
			"unknown limit value": func() bool { return clusterCPU(limitless(Resources{CPU: Amount{Value: nanoPerCore}})).Limits.Complete },
		}},
		{"capacity_aggregate.go NodeView.FreshnessKnown", func() bool { return view(nil).Nodes[0].FreshnessKnown }, map[string]func() bool{
			"no timestamp": func() bool {
				return view(func(s *CapacitySnapshot) { s.Nodes[1].Usage.Timestamp = time.Time{} }).Nodes[0].FreshnessKnown
			},
		}},
		{"capacity_aggregate.go alocavel do node: medido", func() bool { return measured(nodeA(view(nil)).Allocatable) }, merge(map[string]func() bool{
			"unknown": func() bool {
				return measured(nodeA(view(func(s *CapacitySnapshot) { s.Nodes[1].Allocatable = Resources{} })).Allocatable)
			},
			"negative": func() bool {
				return measured(nodeA(view(func(s *CapacitySnapshot) { s.Nodes[1].Allocatable = Resources{CPU: AmountOf(-1)} })).Allocatable)
			},
		}, func() map[string]func() bool {
			m := inventories(func(v CapacityView) Reading { return nodeA(v).Allocatable }, false)
			delete(m, "inventory partial")
			delete(m, "inventory collecting")
			return m
		}())},
		{"capacity_aggregate.go alocavel e uso do cluster: medidos", func() bool { c := clusterCPU(noop); return measured(c.Allocatable) && measured(c.Usage) }, merge(map[string]func() bool{
			"ambiguous name": func() bool { c := clusterCPU(twin); return measured(c.Allocatable) || measured(c.Usage) },
			"node conflict":  func() bool { c := clusterCPU(nodeConflict); return measured(c.Allocatable) || measured(c.Usage) },
			"node without UID": func() bool {
				c := clusterCPU(func(s *CapacitySnapshot) { s.Nodes[0].UID = "" })
				return measured(c.Allocatable) || measured(c.Usage)
			},
			"one unknown": func() bool {
				return measured(clusterCPU(func(s *CapacitySnapshot) { s.Nodes[0].Allocatable = Resources{} }).Allocatable)
			},
			"one future": func() bool {
				return measured(clusterCPU(func(s *CapacitySnapshot) { s.Nodes[0].Usage.Timestamp = capacityNow.Add(time.Hour) }).Usage)
			},
		}, inventories(func(v CapacityView) Reading { return v.Cluster[CapacityCPU].Allocatable }, false), func() map[string]func() bool {
			m := map[string]func() bool{}
			for k, f := range inventories(func(v CapacityView) Reading { return v.Cluster[CapacityCPU].Usage }, false) {
				m["usage "+k] = f
			}
			return m
		}())},
		{"capacity_aggregate.go margem adicional: medida", func() bool { return measured(view(nil).AdditionalAllocatable[CapacityCPU]) }, merge(map[string]func() bool{
			"filter":           func() bool { return measured(view(nil, "apps").AdditionalAllocatable[CapacityCPU]) },
			"partial requests": func() bool { return measured(view(unknownSpec).AdditionalAllocatable[CapacityCPU]) },
			"unknown allocatable": func() bool {
				return measured(view(func(s *CapacitySnapshot) { s.Nodes[1].Allocatable = Resources{} }).AdditionalAllocatable[CapacityCPU])
			},
			"Ready unknown": func() bool {
				return measured(view(func(s *CapacitySnapshot) { s.Nodes[1].Ready = NodeConditionUnknown }).AdditionalAllocatable[CapacityCPU])
			},
			"ambiguous name": func() bool { return measured(view(twin).AdditionalAllocatable[CapacityCPU]) },
			"node conflict":  func() bool { return measured(view(nodeConflict).AdditionalAllocatable[CapacityCPU]) },
		}, inventories(func(v CapacityView) Reading { return v.AdditionalAllocatable[CapacityCPU] }, false), func() map[string]func() bool {
			m := map[string]func() bool{}
			for k, f := range inventories(func(v CapacityView) Reading { return v.AdditionalAllocatable[CapacityCPU] }, true) {
				m["pods "+k] = f
			}
			return m
		}())},
		{"capacity_aggregate.go margem adicional: zero medido sem node elegivel", func() bool { return measured(view(cordonAll).AdditionalAllocatable[CapacityCPU]) }, map[string]func() bool{
			"node inventory partial": func() bool {
				return measured(view(func(s *CapacitySnapshot) { cordonAll(s); s.NodeInventory.State = CoveragePartial }).AdditionalAllocatable[CapacityCPU])
			},
			"pod inventory denied": func() bool {
				return measured(view(func(s *CapacitySnapshot) { cordonAll(s); s.PodInventory.State = CoverageDenied }).AdditionalAllocatable[CapacityCPU])
			},
			"node conflict": func() bool {
				return measured(view(func(s *CapacitySnapshot) { cordonAll(s); nodeConflict(s) }).AdditionalAllocatable[CapacityCPU])
			},
			"filter": func() bool {
				s := completeFixture()
				cordonAll(&s)
				return measured(AggregateCapacity(s, []string{"apps"}, capacityNow).AdditionalAllocatable[CapacityCPU])
			},
		}},
		{"capacity_aggregate.go uso do namespace: medido", func() bool { return measured(namespaceApps(view(nil)).Usage) }, merge(map[string]func() bool{
			"missing container": func() bool {
				return measured(namespaceApps(view(func(s *CapacitySnapshot) {
					s.Pods[1].Containers = append(s.Pods[1].Containers, app("b", cpu(1), cpu(1)))
				})).Usage)
			},
			"conflict": func() bool { return measured(namespaceApps(view(conflict)).Usage) },
			"metrics denied": func() bool {
				return measured(namespaceApps(view(func(s *CapacitySnapshot) { s.PodMetrics.State = ChannelDenied })).Usage)
			},
			"future sample": func() bool {
				return measured(namespaceApps(view(func(s *CapacitySnapshot) { s.Pods[1].Usage.Timestamp = capacityNow.Add(time.Hour) })).Usage)
			},
		}, inventories(func(v CapacityView) Reading { return namespaceApps(v).Usage }, true))},
		{"capacity_aggregate.go requests do node: medidos", func() bool { return measured(nodeA(view(nil)).Requests) }, merge(map[string]func() bool{
			"ambiguous name": func() bool { return measured(nodeA(view(twin)).Requests) },
			"conflict":       func() bool { return measured(nodeA(view(conflict)).Requests) },
			"unknown spec":   func() bool { return measured(nodeA(view(unknownSpec)).Requests) },
		}, inventories(func(v CapacityView) Reading { return nodeA(v).Requests }, true))},
		{"capacity_aggregate.go requests nao agendados: medidos", func() bool {
			return measured(view(func(s *CapacitySnapshot) { s.Pods[1].NodeName = "" }).UnscheduledRequests[CapacityCPU])
		}, merge(map[string]func() bool{
			"pending conflict": func() bool {
				return measured(view(func(s *CapacitySnapshot) {
					s.Pods[1].NodeName = ""
					c := s.Pods[1]
					c.Containers = []ContainerResources{app("app", cpu(9), cpu(9))}
					s.Pods = append(s.Pods, c)
				}).UnscheduledRequests[CapacityCPU])
			},
		}, inventories(func(v CapacityView) Reading { return v.UnscheduledRequests[CapacityCPU] }, true))},
	}
	cases := 0
	for _, p := range points {
		if !p.good() {
			t.Errorf("%s: complete data must stay complete", p.point)
		}
		for injection, bad := range p.bad {
			cases++
			if bad() {
				t.Errorf("%s: %s came out complete", p.point, injection)
			}
		}
	}
	t.Logf("%d points, %d injections", len(points), cases)
}
