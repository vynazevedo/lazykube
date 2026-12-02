package data

import (
	"math"
	"testing"
)

func cpu(milli int64) Resources {
	return Resources{CPU: AmountOf(milli * nanoPerMilli)}
}

func mem(mi int64) Resources {
	return Resources{Memory: AmountOf(mi * bytesPerMi)}
}

func app(name string, req, lim Resources) ContainerResources {
	return ContainerResources{Name: name, Kind: ContainerApp, Requests: req, Limits: lim}
}

func initC(name string, req, lim Resources) ContainerResources {
	return ContainerResources{Name: name, Kind: ContainerInit, Requests: req, Limits: lim}
}

func sidecar(name string, req, lim Resources) ContainerResources {
	return ContainerResources{Name: name, Kind: ContainerSidecar, Requests: req, Limits: lim}
}

func TestPodRequestsFollowKubernetes(t *testing.T) {
	m := nanoPerMilli
	for name, tc := range map[string]struct {
		pod  PodCapacity
		want Reserved
	}{
		"regular containers add up": {
			PodCapacity{SpecKnown: true, Containers: []ContainerResources{app("a", cpu(100), cpu(200)), app("b", cpu(200), cpu(400))}},
			Reserved{Value: 300 * m, Known: true, Declared: true, Complete: true},
		},
		"largest init wins over the regular sum": {
			PodCapacity{SpecKnown: true, Containers: []ContainerResources{initC("i", cpu(500), cpu(500)), app("a", cpu(300), cpu(300))}},
			Reserved{Value: 500 * m, Known: true, Declared: true, Complete: true},
		},
		"sidecars run with the regular containers": {
			PodCapacity{SpecKnown: true, Containers: []ContainerResources{sidecar("s", cpu(50), cpu(50)), app("a", cpu(300), cpu(300))}},
			Reserved{Value: 350 * m, Known: true, Declared: true, Complete: true},
		},
		"init before a sidecar does not carry it": {
			PodCapacity{SpecKnown: true, Containers: []ContainerResources{initC("i", cpu(400), cpu(400)), sidecar("s", cpu(50), cpu(50)), app("a", cpu(300), cpu(300))}},
			Reserved{Value: 400 * m, Known: true, Declared: true, Complete: true},
		},
		"init after a sidecar carries it": {
			PodCapacity{SpecKnown: true, Containers: []ContainerResources{sidecar("s", cpu(50), cpu(50)), initC("i", cpu(400), cpu(400)), app("a", cpu(300), cpu(300))}},
			Reserved{Value: 450 * m, Known: true, Declared: true, Complete: true},
		},
		"overhead is added": {
			PodCapacity{SpecKnown: true, Overhead: cpu(10), Containers: []ContainerResources{app("a", cpu(100), cpu(100))}},
			Reserved{Value: 110 * m, Known: true, Declared: true, Complete: true},
		},
		"pod-level requests replace the containers": {
			PodCapacity{SpecKnown: true, PodRequests: cpu(1000), Overhead: cpu(10), Containers: []ContainerResources{app("a", cpu(300), Resources{})}},
			Reserved{Value: 1010 * m, Known: true, Declared: true, Complete: true},
		},
		"a missing request counts as zero and is reported": {
			PodCapacity{SpecKnown: true, Containers: []ContainerResources{app("a", cpu(100), cpu(100)), app("b", Resources{}, cpu(100))}},
			Reserved{Value: 100 * m, Known: true, Declared: true, Missing: 1, Complete: true},
		},
		"no request at all is declared zero": {
			PodCapacity{SpecKnown: true, Containers: []ContainerResources{app("a", Resources{}, Resources{})}},
			Reserved{Value: 0, Known: true, Missing: 1, Complete: true},
		},
		"ephemeral containers reserve nothing": {
			PodCapacity{SpecKnown: true, Containers: []ContainerResources{app("a", cpu(100), cpu(100)), {Name: "debug", Kind: ContainerEphemeral, Requests: cpu(900)}}},
			Reserved{Value: 100 * m, Known: true, Declared: true, Complete: true},
		},
		"pending resize is not definitive": {
			PodCapacity{SpecKnown: true, ResizePending: true, Containers: []ContainerResources{app("a", cpu(100), cpu(100))}},
			Reserved{Value: 100 * m, Known: true, Declared: true, ResizePending: true},
		},
		"unknown spec is unknown, not zero": {
			PodCapacity{Containers: []ContainerResources{app("a", cpu(100), cpu(100))}},
			Reserved{},
		},
		"negative values are rejected": {
			PodCapacity{SpecKnown: true, Containers: []ContainerResources{app("a", Resources{CPU: AmountOf(-1)}, cpu(100))}},
			Reserved{},
		},
		"negative overhead is rejected": {
			PodCapacity{SpecKnown: true, Overhead: Resources{CPU: AmountOf(-1)}, Containers: []ContainerResources{app("a", cpu(1), cpu(1))}},
			Reserved{},
		},
		"overflow is rejected": {
			PodCapacity{SpecKnown: true, Containers: []ContainerResources{app("a", Resources{CPU: AmountOf(math.MaxInt64)}, Resources{}), app("b", cpu(1), Resources{})}},
			Reserved{},
		},
	} {
		if got := tc.pod.Reservation().Request[CapacityCPU]; got != tc.want {
			t.Errorf("%s: %+v, want %+v", name, got, tc.want)
		}
	}
}

func TestPodLimitsNeedEveryContainer(t *testing.T) {
	m := nanoPerMilli
	for name, tc := range map[string]struct {
		pod  PodCapacity
		want Reserved
	}{
		"all limits set": {
			PodCapacity{SpecKnown: true, Containers: []ContainerResources{app("a", cpu(100), cpu(500)), app("b", cpu(100), cpu(500))}},
			Reserved{Value: 1000 * m, Known: true, Declared: true, Complete: true},
		},
		"one regular without limit is a lower bound": {
			PodCapacity{SpecKnown: true, Containers: []ContainerResources{app("a", cpu(100), cpu(500)), app("b", cpu(100), Resources{})}},
			Reserved{Value: 500 * m, Known: true, Declared: true, Missing: 1},
		},
		"init without limit leaves it incomplete": {
			PodCapacity{SpecKnown: true, Containers: []ContainerResources{initC("i", cpu(100), Resources{}), app("a", cpu(100), cpu(500))}},
			Reserved{Value: 500 * m, Known: true, Declared: true, Missing: 1},
		},
		"pod-level limit completes it": {
			PodCapacity{SpecKnown: true, PodLimits: cpu(2000), Containers: []ContainerResources{app("a", cpu(100), Resources{})}},
			Reserved{Value: 2000 * m, Known: true, Declared: true, Complete: true},
		},
		"an explicit zero limit is no limit": {
			PodCapacity{SpecKnown: true, Containers: []ContainerResources{app("a", cpu(100), cpu(500)), app("b", cpu(100), cpu(0))}},
			Reserved{Value: 500 * m, Known: true, Declared: true, Missing: 1},
		},
		"only zero limits are no limits": {
			PodCapacity{SpecKnown: true, Overhead: cpu(10), Containers: []ContainerResources{app("a", cpu(100), cpu(0))}},
			Reserved{Value: 0, Known: true, Missing: 1},
		},
		"a zero init limit is no limit": {
			PodCapacity{SpecKnown: true, Containers: []ContainerResources{initC("i", cpu(100), cpu(0)), app("a", cpu(100), cpu(500))}},
			Reserved{Value: 500 * m, Known: true, Declared: true, Missing: 1},
		},
		"a zero pod-level limit is no ceiling": {
			PodCapacity{SpecKnown: true, PodLimits: cpu(0), Overhead: cpu(10), Containers: []ContainerResources{app("a", cpu(100), cpu(500))}},
			Reserved{Value: 0, Known: true, Missing: 1},
		},
		"a zero request leaves the limit alone": {
			PodCapacity{SpecKnown: true, Containers: []ContainerResources{app("a", cpu(0), cpu(500))}},
			Reserved{Value: 500 * m, Known: true, Declared: true, Complete: true},
		},
		"no limits at all": {
			PodCapacity{SpecKnown: true, Containers: []ContainerResources{app("a", cpu(100), Resources{})}},
			Reserved{Value: 0, Known: true, Missing: 1},
		},
	} {
		if got := tc.pod.Reservation().Limit[CapacityCPU]; got != tc.want {
			t.Errorf("%s: %+v, want %+v", name, got, tc.want)
		}
	}
	z := PodCapacity{SpecKnown: true, Containers: []ContainerResources{app("a", mem(256), mem(512)), app("b", mem(0), mem(0))}}.Reservation()
	if z.Limit[CapacityMemory].Complete || z.Limit[CapacityMemory].Value != 512*bytesPerMi || !z.Request[CapacityMemory].Declared {
		t.Fatalf("a zero memory limit is no limit, a zero request is a request: %+v", z)
	}
	p := PodCapacity{SpecKnown: true, Containers: []ContainerResources{
		sidecar("s", mem(64), mem(128)), initC("i", mem(512), mem(512)), app("a", mem(256), mem(512)),
	}}
	r := p.Reservation()
	if got := r.Request[CapacityMemory]; got.Value != 576*bytesPerMi || !got.Complete {
		t.Fatalf("memory follows the same rules: %+v", got)
	}
	if got := r.Limit[CapacityMemory]; got.Value != 640*bytesPerMi || !got.Complete {
		t.Fatalf("memory limit: %+v", got)
	}
	if r.Requests.Memory != AmountOf(576*bytesPerMi) || r.Requests.CPU != AmountOf(0) || r.Request[CapacityCPU].Declared {
		t.Fatalf("resources view: %+v", r.Requests)
	}
}
