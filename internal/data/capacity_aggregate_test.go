package data

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

var capacityNow = time.Date(2026, 12, 2, 12, 10, 0, 0, time.UTC)

func cores(c float64) int64 { return int64(c * float64(nanoPerCore)) }

func gi(g float64) int64 { return int64(g * float64(bytesPerGi)) }

func res(c float64, g float64) Resources {
	return Resources{CPU: AmountOf(cores(c)), Memory: AmountOf(gi(g))}
}

func sample(c, g float64, at time.Time) *UsageSample {
	return &UsageSample{Timestamp: at, Window: 30 * time.Second, Usage: res(c, g)}
}

func podUsageAt(c, g float64, at time.Time) *PodUsageSample {
	return &PodUsageSample{Timestamp: at, Window: 30 * time.Second, Containers: []ContainerUsage{{Name: "app", Usage: res(c, g)}}}
}

func pod(uid, ns, node string, req, lim Resources, usage *PodUsageSample) PodCapacity {
	return PodCapacity{UID: uid, Namespace: ns, Name: uid, NodeName: node, Phase: PodPhaseRunning, SpecKnown: true, CreatedAt: capacityNow.Add(-time.Hour),
		Containers: []ContainerResources{{Name: "app", Kind: ContainerApp, Requests: req, Limits: lim}}, Usage: usage}
}

func specFixture() CapacitySnapshot {
	at := capacityNow.Add(-10 * time.Second)
	return CapacitySnapshot{
		ObservedAt:    capacityNow,
		Scope:         CapacityScope{AllNamespaces: true},
		NodeInventory: Coverage{State: CoverageComplete},
		PodInventory:  Coverage{State: CoverageComplete},
		NodeMetrics:   MetricsChannel{State: ChannelServed},
		PodMetrics:    MetricsChannel{State: ChannelServed},
		Nodes: []NodeCapacity{
			{UID: "node-b-uid", Name: "node-b", CreatedAt: capacityNow.Add(-time.Hour), Allocatable: res(4, 8), PodsCapacity: AmountOf(110), Ready: NodeConditionTrue, Unschedulable: true, Usage: sample(1, 2, at)},
			{UID: "node-a-uid", Name: "node-a", CreatedAt: capacityNow.Add(-time.Hour), Allocatable: res(4, 8), PodsCapacity: AmountOf(110), Ready: NodeConditionTrue, MemoryPressure: NodeConditionTrue,
				Taints: []NodeTaint{{Key: "node.kubernetes.io/memory-pressure", Effect: "NoSchedule"}}, Usage: sample(3, 6, at)},
		},
		Pods: []PodCapacity{
			pod("big-a", "kube-system", "node-a", res(3, 7.5), res(7, 15.5), podUsageAt(2.5, 5.75, at)),
			pod("api-a", "apps", "node-a", res(1, 0.5), res(1, 0.5), podUsageAt(0.5, 0.25, at)),
			pod("big-b", "kube-system", "node-b", res(2, 4), res(4, 8), podUsageAt(0.5, 1.5, at)),
			pod("api-b", "apps", "node-b", Resources{}, Resources{}, podUsageAt(0.25, 0.125, at)),
		},
	}
}

func TestCapacityMatchesTheHandComputedFixture(t *testing.T) {
	v := AggregateCapacity(specFixture(), nil, capacityNow)
	if !v.Global || len(v.Nodes) != 2 || v.Nodes[0].Name != "node-a" || v.Nodes[1].Name != "node-b" {
		t.Fatalf("global view of both nodes in name order: %+v", v)
	}
	cpu, mem := v.Cluster[CapacityCPU], v.Cluster[CapacityMemory]
	for _, c := range []struct {
		got, want string
	}{
		{cpu.Usage.Text(CapacityCPU), "4 cores"},
		{cpu.Requests.Text(CapacityCPU), "6 cores"},
		{cpu.Limits.Text(CapacityCPU), "limits conhecidos >=12 cores; 1 sem limite"},
		{cpu.Allocatable.Text(CapacityCPU), "8 cores"},
		{cpu.UsageOfA.Text(), "50%"},
		{cpu.RequestsOfA.Text(), "75%"},
		{cpu.LimitsOfA.Text(), ">=150%"},
		{mem.Usage.Text(CapacityMemory), "8Gi"},
		{mem.Requests.Text(CapacityMemory), "12Gi"},
		{mem.Allocatable.Text(CapacityMemory), "16Gi"},
		{mem.RequestsOfA.Text(), "75%"},
		{mem.LimitsOfA.Text(), ">=150%"},
	} {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
	if cpu.NoRequest != 1 || cpu.Limits.Complete || cpu.Limits.NoLimit != 1 || !cpu.RequestsOfA.Global {
		t.Fatalf("missing request and limit are counted: %+v", cpu)
	}
	a := v.Nodes[0]
	if a.Totals[CapacityCPU].Requests.Value != cores(4) || a.Totals[CapacityMemory].Limits.Value != gi(16) || !a.Totals[CapacityMemory].Limits.Complete || a.Totals[CapacityCPU].RequestsOfA.Text() != "100%" || a.Totals[CapacityCPU].UsageOfA.Text() != "75%" {
		t.Fatalf("node-a: %+v", a.Totals)
	}
	if a.Pods != 2 || !slices.Equal(a.Pressure, []string{"Memory"}) || a.Cordoned || len(a.Taints) != 1 || a.PodsCapacity != AmountOf(110) {
		t.Fatalf("node-a infra: %+v", a)
	}
	if !v.Nodes[1].Cordoned || v.Nodes[1].Totals[CapacityCPU].Allocatable.Value != cores(4) {
		t.Fatal("a cordoned node stays in the physical totals")
	}
	if v.AdditionalAllocatable[CapacityCPU].Text(CapacityCPU) != "0m" {
		t.Fatalf("additional allocatable only on ready schedulable nodes: %+v", v.AdditionalAllocatable)
	}
	apps := v.Namespaces[0]
	if apps.Name != "apps" || apps.Totals[CapacityCPU].Usage.Text(CapacityCPU) != "750m" || apps.Totals[CapacityMemory].Usage.Text(CapacityMemory) != "384Mi" ||
		apps.Totals[CapacityCPU].Requests.Text(CapacityCPU) != "1 core" || apps.Totals[CapacityCPU].Limits.Text(CapacityCPU) != "limits conhecidos >=1 core; 1 sem limite" || apps.Totals[CapacityCPU].RequestsOfA.State != RatioUnavailable {
		t.Fatalf("namespace apps: %+v", apps.Totals)
	}
	if v.RejectedSamples != 0 || v.DuplicateEntities != 0 || v.OrphanPods != 0 || v.UnscheduledPods != 0 {
		t.Fatalf("clean fixture: %+v", v)
	}
}

func TestCapacityNodeUsageComesFromNodeMetrics(t *testing.T) {
	s := specFixture()
	for i := range s.Pods {
		s.Pods[i].Usage = nil
	}
	v := AggregateCapacity(s, nil, capacityNow)
	if v.Cluster[CapacityCPU].Usage.Value != cores(4) {
		t.Fatal("pod metrics never replace node metrics")
	}
	s = specFixture()
	s.NodeMetrics = MetricsChannel{State: ChannelDenied}
	if v := AggregateCapacity(s, nil, capacityNow); v.Cluster[CapacityCPU].Usage.State != ReadingDenied || v.Namespaces[0].Totals[CapacityCPU].Usage.Value != cores(0.75) {
		t.Fatal("node metrics denied with pod metrics served")
	}
	s = specFixture()
	s.PodMetrics = MetricsChannel{State: ChannelDenied}
	if v := AggregateCapacity(s, nil, capacityNow); v.Cluster[CapacityCPU].Usage.Value != cores(4) || v.Namespaces[0].Totals[CapacityCPU].Usage.State != ReadingDenied {
		t.Fatal("pod metrics denied with node metrics served")
	}
}

func TestCapacityStatesStayDistinct(t *testing.T) {
	at := capacityNow.Add(-10 * time.Second)
	for name, tc := range map[string]struct {
		change func(*CapacitySnapshot)
		want   string
	}{
		"measured":   {func(*CapacitySnapshot) {}, "4 cores"},
		"zero":       {func(s *CapacitySnapshot) { s.Nodes[0].Usage, s.Nodes[1].Usage = sample(0, 0, at), sample(0, 0, at) }, "0m"},
		"denied":     {func(s *CapacitySnapshot) { s.NodeMetrics = MetricsChannel{State: ChannelDenied} }, "negado"},
		"not served": {func(s *CapacitySnapshot) { s.NodeMetrics = MetricsChannel{State: ChannelNotServed} }, "API metrics nao servida"},
		"unknown":    {func(s *CapacitySnapshot) { s.NodeMetrics = MetricsChannel{State: ChannelUnknown, Reason: "timeout"} }, "? desconhecido"},
		"collecting": {func(s *CapacitySnapshot) { s.NodeMetrics.State = ChannelCollecting; s.Nodes[0].Usage = nil }, "coletando 1/2"},
		"partial":    {func(s *CapacitySnapshot) { s.Nodes[1].Usage = nil }, "1 core parcial 1/2"},
		"stale":      {func(s *CapacitySnapshot) { s.Nodes[1].Usage.Timestamp = capacityNow.Add(-61 * time.Second) }, "1 core parcial 1/2"},
		"no nodes":   {func(s *CapacitySnapshot) { s.Nodes = nil }, "? desconhecido"},
	} {
		s := specFixture()
		tc.change(&s)
		if got := AggregateCapacity(s, nil, capacityNow).Cluster[CapacityCPU].Usage.Text(CapacityCPU); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
	s := specFixture()
	s.Nodes[0].Usage.Timestamp = capacityNow.Add(-61 * time.Second)
	v := AggregateCapacity(s, nil, capacityNow)
	if got := v.Nodes[1].Totals[CapacityCPU].Usage.Text(CapacityCPU); got != "1 core stale: 1m1s" {
		t.Fatalf("a stale node keeps its labelled value: %q", got)
	}
	if v.Cluster[CapacityCPU].UsageOfA.State != RatioUnavailable {
		t.Fatal("stale values are excluded from current conclusions")
	}
	s = specFixture()
	s.Nodes[0].Usage.Window = 45 * time.Second
	s.Nodes[0].Usage.Timestamp = capacityNow.Add(-80 * time.Second)
	if AggregateCapacity(s, nil, capacityNow).Nodes[0].Totals[CapacityCPU].Usage.State != ReadingMeasured {
		t.Fatal("stale only beyond twice the window")
	}
	s = specFixture()
	s.Nodes[0].Usage.Window = 5 * time.Second
	s.Nodes[0].Usage.Timestamp = capacityNow.Add(-25 * time.Second)
	if AggregateCapacity(s, nil, capacityNow).Nodes[1].Totals[CapacityCPU].Usage.State != ReadingMeasured {
		t.Fatal("a short window still waits 30s before stale")
	}
	s.Nodes[0].Usage.Timestamp = capacityNow.Add(-31 * time.Second)
	if AggregateCapacity(s, nil, capacityNow).Nodes[1].Totals[CapacityCPU].Usage.State != ReadingStale {
		t.Fatal("past 30s a short window is stale")
	}
	s = specFixture()
	s.Nodes[0].Usage.Timestamp, s.Nodes[1].Usage.Timestamp = time.Time{}, time.Time{}
	if u := AggregateCapacity(s, nil, capacityNow).Cluster[CapacityCPU].Usage; u.State != ReadingMeasured || u.FreshnessKnown {
		t.Fatalf("a missing timestamp keeps the value with unknown freshness: %+v", u)
	}
}

func TestCapacityRejectsInvalidSamples(t *testing.T) {
	at := capacityNow.Add(-10 * time.Second)
	for name, change := range map[string]func(*CapacitySnapshot){
		"negative node usage":        func(s *CapacitySnapshot) { s.Nodes[0].Usage.Usage.CPU = AmountOf(-1) },
		"node sample before the UID": func(s *CapacitySnapshot) { s.Nodes[0].Usage.Timestamp = s.Nodes[0].CreatedAt.Add(-time.Second) },
		"negative pod usage":         func(s *CapacitySnapshot) { s.Pods[1].Usage.Containers[0].Usage.CPU = AmountOf(-1) },
		"duplicate container": func(s *CapacitySnapshot) {
			s.Pods[1].Usage.Containers = append(s.Pods[1].Usage.Containers, s.Pods[1].Usage.Containers[0])
		},
		"pod sample before the UID": func(s *CapacitySnapshot) { s.Pods[1].CreatedAt = at.Add(time.Second) },
	} {
		s := specFixture()
		change(&s)
		v := AggregateCapacity(s, nil, capacityNow)
		if v.RejectedSamples != 1 {
			t.Errorf("%s: rejected %d", name, v.RejectedSamples)
		}
		if v.Cluster[CapacityCPU].Usage.State == ReadingMeasured && v.Namespaces[0].Totals[CapacityCPU].Usage.State == ReadingMeasured {
			t.Errorf("%s: an invalid sample never completes a total", name)
		}
	}
	s := specFixture()
	s.Nodes = append(s.Nodes, s.Nodes[0])
	s.Pods = append(s.Pods, s.Pods[0], PodCapacity{Namespace: "apps"})
	v := AggregateCapacity(s, nil, capacityNow)
	if r := v.Cluster[CapacityCPU].Requests; v.DuplicateEntities != 2 || v.ConflictingEntities != 1 || len(v.Nodes) != 2 || r.State != ReadingPartial || r.Value != cores(6) || r.Observed != 4 || r.Total != 5 {
		t.Fatalf("identical copies count once, an entity without UID leaves the total partial: %+v %+v", v, r)
	}
}

func TestCapacityNamespaceFilterNeverRescalesInfra(t *testing.T) {
	all := AggregateCapacity(specFixture(), nil, capacityNow)
	apps := AggregateCapacity(specFixture(), []string{"apps"}, capacityNow)
	if apps.Global || apps.Cluster[CapacityCPU].RequestsOfA.Global || apps.Cluster[CapacityCPU].LimitsOfA.Global {
		t.Fatal("a filtered view is never a global conclusion")
	}
	for _, res := range CapacityResources {
		if apps.Cluster[res].Usage != all.Cluster[res].Usage || apps.Cluster[res].Allocatable != all.Cluster[res].Allocatable || !apps.Cluster[res].UsageOfA.Global {
			t.Fatal("infra usage and allocatable stay whole")
		}
	}
	if apps.Cluster[CapacityCPU].Requests.Value != cores(1) || len(apps.Namespaces) != 1 || apps.Nodes[0].Pods != 1 {
		t.Fatalf("reservations follow the filter: %+v", apps.Cluster[CapacityCPU].Requests)
	}
	if apps.AdditionalAllocatable[CapacityCPU].State != ReadingUnknown {
		t.Fatal("margin needs every reservation")
	}
	s := specFixture()
	s.Scope = CapacityScope{Namespaces: []string{"apps"}}
	if AggregateCapacity(s, nil, capacityNow).Global {
		t.Fatal("a namespaced source never yields a global view")
	}
	s = specFixture()
	s.PodInventory = Coverage{State: CoveragePartial, Evaluated: 3, Total: 4}
	v := AggregateCapacity(s, nil, capacityNow)
	if v.Global || v.Cluster[CapacityCPU].Requests.State != ReadingPartial || v.Cluster[CapacityCPU].RequestsOfA.State != RatioUnavailable {
		t.Fatalf("partial pod inventory: %+v", v.Cluster[CapacityCPU].Requests)
	}
	s = specFixture()
	s.NodeInventory = Coverage{State: CoveragePartial}
	if v := AggregateCapacity(s, nil, capacityNow); v.Cluster[CapacityCPU].Allocatable.State != ReadingPartial || v.Cluster[CapacityCPU].RequestsOfA.State != RatioUnavailable {
		t.Fatal("partial node inventory never yields a cluster denominator")
	}
}

func TestCapacityPodLifecycle(t *testing.T) {
	s := specFixture()
	pending := pod("queued", "apps", "", res(1, 1), res(1, 1), nil)
	pending.Phase = PodPhasePending
	done := pod("done", "apps", "node-a", res(9, 9), res(9, 9), nil)
	done.Phase = PodPhaseSucceeded
	failed := pod("failed", "apps", "node-a", res(9, 9), res(9, 9), nil)
	failed.Phase = PodPhaseFailed
	leaving := pod("leaving", "apps", "node-b", res(0.5, 0.5), res(0.5, 0.5), nil)
	leaving.Terminating = true
	orphan := pod("orphan", "apps", "gone", res(0.25, 0.25), res(0.25, 0.25), nil)
	s.Pods = append(s.Pods, pending, done, failed, leaving, orphan)
	v := AggregateCapacity(s, nil, capacityNow)
	if v.UnscheduledPods != 1 || v.UnscheduledRequests[CapacityCPU].Text(CapacityCPU) != "1 core" {
		t.Fatalf("pending demand is separate: %+v", v.UnscheduledRequests)
	}
	if v.Nodes[0].Totals[CapacityCPU].Requests.Value != cores(4) || v.Nodes[1].Totals[CapacityCPU].Requests.Value != cores(2.5) {
		t.Fatal("terminal pods release, terminating pods still reserve, pending never lands on a node")
	}
	if v.OrphanPods != 1 || v.Cluster[CapacityCPU].Requests.Value != cores(6.75) {
		t.Fatalf("a pod on an unobserved node still counts in the cluster: %+v", v.Cluster[CapacityCPU].Requests)
	}
	resizing := specFixture()
	resizing.Pods[1].ResizePending = true
	if r := AggregateCapacity(resizing, nil, capacityNow).Cluster[CapacityCPU].Requests; r.State != ReadingPartial || r.Observed != 3 || r.Total != 4 {
		t.Fatalf("a pending resize keeps the total partial: %+v", r)
	}
	unknown := specFixture()
	unknown.Pods[0].SpecKnown = false
	if r := AggregateCapacity(unknown, nil, capacityNow).Cluster[CapacityCPU].Requests; r.State != ReadingPartial || r.Text(CapacityCPU) != "3 cores parcial 3/4" {
		t.Fatalf("an unknown spec is not zero: %+v", r)
	}
}

func TestCapacityRatiosNeedAPositiveCompleteDenominator(t *testing.T) {
	m := Reading{State: ReadingMeasured, Value: 10}
	for name, tc := range map[string]struct {
		r    Ratio
		want string
	}{
		"complete":            {ratio(m, true, Reading{State: ReadingMeasured, Value: 8}, true), "125%"},
		"zero denominator":    {ratio(m, true, Reading{State: ReadingMeasured}, true), "--"},
		"partial denominator": {ratio(m, true, Reading{State: ReadingPartial, Value: 8}, true), "--"},
		"partial numerator":   {ratio(Reading{State: ReadingPartial, Value: 10}, true, Reading{State: ReadingMeasured, Value: 8}, true), "--"},
		"lower bound":         {ratio(m, false, Reading{State: ReadingMeasured, Value: 8}, true), ">=125%"},
	} {
		if got := tc.r.Text(); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
	s := specFixture()
	s.Nodes[0].Allocatable.CPU = Amount{}
	if v := AggregateCapacity(s, nil, capacityNow); v.Cluster[CapacityCPU].RequestsOfA.State != RatioUnavailable || v.Cluster[CapacityCPU].Allocatable.State != ReadingPartial {
		t.Fatal("an unknown allocatable leaves the denominator partial")
	}
}

func TestCapacityIsDeterministic(t *testing.T) {
	want := AggregateCapacity(specFixture(), nil, capacityNow)
	for range 20 {
		s := specFixture()
		slices.Reverse(s.Nodes)
		slices.Reverse(s.Pods)
		got := AggregateCapacity(s, nil, capacityNow)
		if len(got.Nodes) != len(want.Nodes) || got.Nodes[0].UID != want.Nodes[0].UID || got.Cluster != want.Cluster || got.Namespaces[0].Name != want.Namespaces[0].Name || got.Namespaces[1].Totals != want.Namespaces[1].Totals {
			t.Fatal("input order never changes the result")
		}
	}
	s := specFixture()
	s.Pods[0].Containers[0].Requests.CPU = AmountOf(1 << 62)
	s.Pods[2].Containers[0].Requests.CPU = AmountOf(1 << 62)
	if r := AggregateCapacity(s, nil, capacityNow).Cluster[CapacityCPU].Requests; r.State != ReadingUnknown {
		t.Fatalf("an overflowing sum is unknown: %+v", r)
	}
}

func TestCapacityPodUsageNeedsEveryRunningContainer(t *testing.T) {
	at := capacityNow.Add(-10 * time.Second)
	for name, tc := range map[string]struct {
		change func(*PodCapacity)
		state  ReadingState
		text   string
	}{
		"every container measured":  {func(*PodCapacity) {}, ReadingMeasured, "500m"},
		"second app without metric": {func(p *PodCapacity) { p.Containers = append(p.Containers, app("second", cpu(100), cpu(200))) }, ReadingPartial, "500m parcial 1/2"},
		"sidecar without metric":    {func(p *PodCapacity) { p.Containers = append(p.Containers, sidecar("proxy", cpu(10), cpu(10))) }, ReadingPartial, "500m parcial 1/2"},
		"finished init is not expected": {func(p *PodCapacity) {
			p.Containers = append([]ContainerResources{initC("setup", cpu(100), cpu(100))}, p.Containers...)
		}, ReadingMeasured, "500m"},
		"unknown spec":                           {func(p *PodCapacity) { p.SpecKnown = false }, ReadingPartial, "500m parcial"},
		"metric of an unexpected container only": {func(p *PodCapacity) { p.Usage.Containers[0].Name = "debug" }, ReadingPartial, "500m parcial 0/1"},
	} {
		p := pod("api-a", "apps", "node-a", res(1, 0.5), res(1, 0.5), podUsageAt(0.5, 0.25, at))
		tc.change(&p)
		got, valid := podUsage(p, MetricsChannel{State: ChannelServed}, capacityNow, CapacityCPU)
		if !valid || got.State != tc.state || got.Text(CapacityCPU) != tc.text {
			t.Errorf("%s: %+v %q", name, got, got.Text(CapacityCPU))
		}
	}
	s := specFixture()
	s.Pods[1].Containers = append(s.Pods[1].Containers, app("second", cpu(100), cpu(200)))
	u := AggregateCapacity(s, nil, capacityNow).Namespaces[0].Totals[CapacityCPU].Usage
	if u.State != ReadingPartial || u.Observed != 1 || u.Total != 2 || u.Text(CapacityCPU) != "250m parcial 1/2" {
		t.Fatalf("a partially measured pod never completes its namespace: %+v", u)
	}
}

func TestCapacityInventoryCoverageReachesEveryTotal(t *testing.T) {
	type field struct {
		name string
		get  func(CapacityView) Reading
	}
	fields := []field{
		{"cluster requests", func(v CapacityView) Reading { return v.Cluster[CapacityCPU].Requests }},
		{"cluster limits", func(v CapacityView) Reading { return v.Cluster[CapacityCPU].Limits.Reading }},
		{"node requests", func(v CapacityView) Reading { return v.Nodes[0].Totals[CapacityCPU].Requests }},
		{"namespace usage", func(v CapacityView) Reading { return v.Namespaces[0].Totals[CapacityCPU].Usage }},
		{"namespace requests", func(v CapacityView) Reading { return v.Namespaces[0].Totals[CapacityCPU].Requests }},
		{"additional allocatable", func(v CapacityView) Reading { return v.AdditionalAllocatable[CapacityCPU] }},
	}
	for name, tc := range map[string]struct {
		inventory Coverage
		want      ReadingState
		text      string
	}{
		"partial":     {Coverage{State: CoveragePartial, Evaluated: 4, Total: 5}, ReadingPartial, "parcial 4/5"},
		"collecting":  {Coverage{State: CoverageCollecting, Evaluated: 1, Total: 5}, ReadingCollecting, "coletando 1/5"},
		"stale":       {Coverage{State: CoverageStale, ObservedAt: capacityNow.Add(-2 * time.Minute)}, ReadingStale, "stale: 2m0s"},
		"denied":      {Coverage{State: CoverageDenied}, ReadingDenied, "negado"},
		"unavailable": {Coverage{State: CoverageUnavailable}, ReadingUnknown, "? desconhecido"},
	} {
		s := specFixture()
		s.PodInventory = tc.inventory
		v := AggregateCapacity(s, nil, capacityNow)
		if v.Global || v.PodsComplete {
			t.Errorf("%s: an incomplete pod inventory is never global", name)
		}
		for _, f := range fields {
			got := f.get(v)
			if f.name == "additional allocatable" && tc.want != ReadingDenied {
				if got.State == ReadingMeasured {
					t.Errorf("%s %s: %+v", name, f.name, got)
				}
				continue
			}
			if got.State != tc.want || !strings.Contains(got.Text(CapacityCPU), tc.text) {
				t.Errorf("%s %s: %+v %q", name, f.name, got, got.Text(CapacityCPU))
			}
		}
	}
	s := specFixture()
	s.Pods = nil
	s.PodInventory = Coverage{State: CoverageDenied}
	if r := AggregateCapacity(s, nil, capacityNow).Cluster[CapacityCPU].Requests; r.State != ReadingDenied || r.Text(CapacityCPU) != "negado" {
		t.Fatalf("denied inventory without pods is denied, not 0m: %+v %q", r, r.Text(CapacityCPU))
	}
	s = specFixture()
	s.Pods = nil
	s.NodeInventory = Coverage{State: CoveragePartial, Evaluated: 2, Total: 3}
	v := AggregateCapacity(s, nil, capacityNow)
	if m := v.AdditionalAllocatable[CapacityCPU]; m.State != ReadingPartial || m.Text(CapacityCPU) != "4 cores parcial 2/3" {
		t.Fatalf("a partial node inventory keeps the margin partial: %+v", m)
	}
	if a := v.Cluster[CapacityCPU].Allocatable; a.State != ReadingPartial || a.Observed != 2 || a.Total != 3 {
		t.Fatalf("allocatable carries the node inventory counts: %+v", a)
	}
	s.NodeInventory = Coverage{State: CoverageDenied}
	v = AggregateCapacity(s, nil, capacityNow)
	if v.Cluster[CapacityCPU].Allocatable.State != ReadingDenied || v.Cluster[CapacityCPU].Usage.State != ReadingDenied || v.AdditionalAllocatable[CapacityCPU].State != ReadingDenied {
		t.Fatal("denied node inventory stays denied")
	}
}

func TestCapacityConflictingDuplicatesNeverDependOnOrder(t *testing.T) {
	conflicting := func(reverse bool) CapacityView {
		s := specFixture()
		other := s.Pods[1]
		other.Containers = []ContainerResources{app("app", cpu(2000), cpu(3000))}
		s.Pods = append(s.Pods, other)
		node := s.Nodes[0]
		node.Allocatable = res(64, 128)
		s.Nodes = append(s.Nodes, node)
		if reverse {
			slices.Reverse(s.Pods)
			slices.Reverse(s.Nodes)
		}
		return AggregateCapacity(s, nil, capacityNow)
	}
	a, b := conflicting(false), conflicting(true)
	if a.Cluster != b.Cluster || a.AdditionalAllocatable != b.AdditionalAllocatable || len(a.Namespaces) != len(b.Namespaces) || a.Namespaces[0].Totals != b.Namespaces[0].Totals || len(a.Nodes) != len(b.Nodes) {
		t.Fatal("the same conflict gives the same view in any order")
	}
	if a.ConflictingEntities != 2 || a.DuplicateEntities != 0 {
		t.Fatalf("conflicts are counted: %+v", a)
	}
	r := a.Cluster[CapacityCPU].Requests
	if r.State != ReadingPartial || r.Observed != 3 || r.Total != 4 || r.Value != cores(5) {
		t.Fatalf("a conflicting pod is left out and keeps the total partial: %+v", r)
	}
	if al := a.Cluster[CapacityCPU].Allocatable; al.State != ReadingPartial || al.Value != cores(4) || a.Cluster[CapacityCPU].RequestsOfA.State != RatioUnavailable {
		t.Fatalf("a conflicting node is left out of the denominator: %+v", al)
	}
	if ns := a.Namespaces[0].Totals[CapacityCPU]; ns.Requests.State != ReadingPartial || ns.Usage.State != ReadingPartial {
		t.Fatalf("the shared namespace knows it lost a pod: %+v", ns)
	}
	if node := a.Nodes[0]; node.Name != "node-a" || node.Totals[CapacityCPU].Requests.State != ReadingPartial {
		t.Fatalf("the shared node knows it lost a pod: %+v", node.Totals[CapacityCPU].Requests)
	}
	s := specFixture()
	twin := s.Nodes[1]
	twin.UID = "node-a-recreated"
	s.Nodes = append(s.Nodes, twin)
	v := AggregateCapacity(s, nil, capacityNow)
	slices.Reverse(s.Nodes)
	w := AggregateCapacity(s, nil, capacityNow)
	if v.AmbiguousPods != 2 || v.Cluster != w.Cluster || v.Nodes[0].Totals != w.Nodes[0].Totals {
		t.Fatalf("pods on a node name shared by two UIDs are not attributed: %d", v.AmbiguousPods)
	}
	for _, n := range v.Nodes {
		if n.Name == "node-a" && (n.Pods != 0 || n.Totals[CapacityCPU].Requests.State == ReadingMeasured) {
			t.Fatalf("an ambiguous node never claims complete reservations: %+v", n)
		}
	}
}

func TestCapacitySweepNeverCompletesWithMissingData(t *testing.T) {
	s := specFixture()
	pending := s.Pods[1]
	pending.NodeName = ""
	pending.Phase = PodPhasePending
	s.Pods = append(s.Pods, pending)
	v := AggregateCapacity(s, nil, capacityNow)
	if u := v.UnscheduledRequests[CapacityCPU]; u.State != ReadingUnknown || u.Total != 1 {
		t.Fatalf("a conflict between a pending and a scheduled copy reaches the unscheduled demand: %+v", u)
	}
	if v.Nodes[0].Totals[CapacityCPU].Requests.State != ReadingPartial {
		t.Fatal("and the node of the scheduled copy")
	}
	if f := AggregateCapacity(s, []string{"kube-system"}, capacityNow); f.Cluster[CapacityCPU].Requests.State != ReadingMeasured || f.Cluster[CapacityCPU].Requests.Value != cores(5) {
		t.Fatalf("a conflict outside the filter leaves the filtered totals alone: %+v", f.Cluster[CapacityCPU].Requests)
	}
	s = specFixture()
	gone := s.Pods[1]
	gone.Phase = PodPhaseSucceeded
	s.Pods[1].Phase = PodPhaseFailed
	s.Pods = append(s.Pods, gone)
	if r := AggregateCapacity(s, nil, capacityNow).Cluster[CapacityCPU].Requests; r.State != ReadingMeasured || r.Value != cores(5) {
		t.Fatalf("conflicting copies that are all terminal reserve nothing: %+v", r)
	}
	for ready, want := range map[NodeCondition]ReadingState{NodeConditionUnknown: ReadingPartial, NodeConditionFalse: ReadingMeasured} {
		s = specFixture()
		s.Nodes[0].Unschedulable = false
		s.Nodes[0].Ready = ready
		if m := AggregateCapacity(s, nil, capacityNow).AdditionalAllocatable[CapacityCPU]; m.State != want {
			t.Errorf("Ready %q: additional allocatable %+v", ready, m)
		}
	}
	s = specFixture()
	s.Nodes[1].DiskPressure = NodeConditionFalse
	s.Nodes[1].PIDPressure = NodeConditionUnknown
	s.Nodes[1].PodsCapacity = AmountOf(-1)
	n := AggregateCapacity(s, nil, capacityNow).Nodes[0]
	if !slices.Equal(n.Pressure, []string{"Memory"}) || !slices.Equal(n.PressureUnknown, []string{"PID"}) || n.PodsCapacity.Known {
		t.Fatalf("unknown pressure is not False and a negative capacity is unknown: %+v", n)
	}
}

func TestCapacityFutureSamplesNeverLookCurrent(t *testing.T) {
	for name, tc := range map[string]struct {
		ahead time.Duration
		state ReadingState
		text  string
	}{
		"within the clock tolerance": {capacityClockSkew, ReadingMeasured, "1 core"},
		"just beyond the tolerance":  {capacityClockSkew + time.Second, ReadingUnknown, "? relogio adiantado 3s"},
		"a day ahead":                {24 * time.Hour, ReadingUnknown, "? relogio adiantado 24h0m0s"},
	} {
		s := specFixture()
		for i := range s.Nodes {
			s.Nodes[i].Usage.Timestamp = capacityNow.Add(tc.ahead)
		}
		v := AggregateCapacity(s, nil, capacityNow)
		n := v.Nodes[1].Totals[CapacityCPU]
		if n.Usage.State != tc.state || n.Usage.Text(CapacityCPU) != tc.text || n.Usage.Skew != tc.ahead {
			t.Errorf("%s: node usage %+v %q", name, n.Usage, n.Usage.Text(CapacityCPU))
		}
		if tc.state != ReadingMeasured && (n.UsageOfA.State == RatioComplete || v.Cluster[CapacityCPU].Usage.State == ReadingMeasured || v.Cluster[CapacityCPU].UsageOfA.State == RatioComplete || v.FutureSamples != 2) {
			t.Errorf("%s: a future sample never completes usage: %+v %d", name, v.Cluster[CapacityCPU], v.FutureSamples)
		}
	}
	s := specFixture()
	s.Pods[1].Usage.Timestamp = capacityNow.Add(time.Hour)
	v := AggregateCapacity(s, nil, capacityNow)
	if u := v.Namespaces[0].Totals[CapacityCPU].Usage; u.State == ReadingMeasured || v.FutureSamples != 1 {
		t.Fatalf("a future pod sample never completes its namespace: %+v", u)
	}
}

func TestCapacityNodeInventoryReachesEachNode(t *testing.T) {
	for name, tc := range map[string]struct {
		inventory Coverage
		state     ReadingState
		text      string
	}{
		"complete":    {Coverage{State: CoverageComplete}, ReadingMeasured, "4 cores"},
		"partial":     {Coverage{State: CoveragePartial, Evaluated: 2, Total: 3}, ReadingMeasured, "4 cores"},
		"collecting":  {Coverage{State: CoverageCollecting, Evaluated: 2, Total: 3}, ReadingMeasured, "4 cores"},
		"stale":       {Coverage{State: CoverageStale, ObservedAt: capacityNow.Add(-time.Hour)}, ReadingStale, "4 cores stale: 1h0m0s"},
		"denied":      {Coverage{State: CoverageDenied}, ReadingDenied, "negado"},
		"unavailable": {Coverage{State: CoverageUnavailable}, ReadingUnknown, "? desconhecido"},
	} {
		s := specFixture()
		s.NodeInventory = tc.inventory
		v := AggregateCapacity(s, nil, capacityNow)
		n := v.Nodes[0].Totals[CapacityCPU]
		if n.Allocatable.State != tc.state || n.Allocatable.Text(CapacityCPU) != tc.text {
			t.Errorf("%s: node allocatable %+v %q", name, n.Allocatable, n.Allocatable.Text(CapacityCPU))
		}
		complete := tc.state == ReadingMeasured
		if (n.UsageOfA.State == RatioComplete) != complete || (n.RequestsOfA.State == RatioComplete) != complete || (n.LimitsOfA.State == RatioUnavailable) == complete {
			t.Errorf("%s: node ratios %+v %+v %+v", name, n.UsageOfA, n.RequestsOfA, n.LimitsOfA)
		}
		if tc.state == ReadingStale {
			if c := v.Cluster[CapacityCPU].Allocatable; c.State != ReadingStale || c.Value != cores(8) {
				t.Errorf("stale cluster allocatable keeps the cached sum: %+v", c)
			}
		}
	}
}

func TestCapacityAmbiguousNodeNamesStayOutOfPhysicalTotals(t *testing.T) {
	build := func(reverse bool) CapacityView {
		s := specFixture()
		twin := s.Nodes[1]
		twin.UID = "replacement"
		s.Nodes = append(s.Nodes, twin)
		if reverse {
			slices.Reverse(s.Nodes)
		}
		return AggregateCapacity(s, nil, capacityNow)
	}
	v, w := build(false), build(true)
	if !reflect.DeepEqual(v, w) {
		t.Fatal("the same ambiguity gives the same view in any order")
	}
	c := v.Cluster[CapacityCPU]
	if c.Allocatable.State != ReadingPartial || c.Allocatable.Value != cores(4) || c.Allocatable.Observed != 1 || c.Allocatable.Total != 3 {
		t.Errorf("two incarnations of node-a never add to the allocatable: %+v", c.Allocatable)
	}
	if c.Usage.State != ReadingPartial || c.Usage.Value != cores(1) {
		t.Errorf("nor to the usage: %+v", c.Usage)
	}
	if c.UsageOfA.State == RatioComplete || c.RequestsOfA.State == RatioComplete || c.LimitsOfA.State == RatioComplete {
		t.Errorf("cluster ratios: %+v %+v %+v", c.UsageOfA, c.RequestsOfA, c.LimitsOfA)
	}
	if m := v.AdditionalAllocatable[CapacityCPU]; m.State == ReadingMeasured {
		t.Errorf("additional allocatable: %+v", m)
	}
	for _, n := range v.Nodes {
		if n.Name == "node-a" && (n.Totals[CapacityCPU].Usage.State != ReadingUnknown || n.Totals[CapacityCPU].UsageOfA.State != RatioUnavailable) {
			t.Errorf("metrics keyed by an ambiguous name belong to neither node: %+v", n.Totals[CapacityCPU].Usage)
		}
	}
}
