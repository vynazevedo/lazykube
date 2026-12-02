package data

import "testing"

func TestPodResourcesMatchOfficialHelper(t *testing.T) {
	cpuOf := func(value string) Resources {
		switch value {
		case "":
			return Resources{}
		case "0":
			return Resources{CPU: AmountOf(0)}
		case "0.1m":
			return Resources{CPU: AmountOf(100_000)}
		case "100m":
			return Resources{CPU: AmountOf(100 * nanoPerMilli)}
		case "2":
			return Resources{CPU: AmountOf(2 * nanoPerCore)}
		case "1k":
			return Resources{CPU: AmountOf(1000 * nanoPerCore)}
		case "10m":
			return Resources{CPU: AmountOf(10 * nanoPerMilli)}
		case "200m":
			return Resources{CPU: AmountOf(200 * nanoPerMilli)}
		case "3":
			return Resources{CPU: AmountOf(3 * nanoPerCore)}
		}
		t.Fatalf("value %q", value)
		return Resources{}
	}
	for _, tc := range []struct {
		regular, overhead, kind, podLevel string
		requests, limits                  int64
	}{
		{"", "", "init", "", 0, 0},
		{"", "", "init", "3", 3000000000, 3000000000},
		{"", "", "sidecar", "", 0, 0},
		{"", "", "sidecar", "3", 3000000000, 3000000000},
		{"", "10m", "init", "", 10000000, 0},
		{"", "10m", "init", "3", 3010000000, 3010000000},
		{"", "10m", "sidecar", "", 10000000, 0},
		{"", "10m", "sidecar", "3", 3010000000, 3010000000},
		{"0", "", "init", "", 0, 0},
		{"0", "", "init", "3", 3000000000, 3000000000},
		{"0", "", "sidecar", "", 0, 0},
		{"0", "", "sidecar", "3", 3000000000, 3000000000},
		{"0", "10m", "init", "", 10000000, 0},
		{"0", "10m", "init", "3", 3010000000, 3010000000},
		{"0", "10m", "sidecar", "", 10000000, 0},
		{"0", "10m", "sidecar", "3", 3010000000, 3010000000},
		{"0.1m", "", "init", "", 200000000, 200000000},
		{"0.1m", "", "init", "3", 3000000000, 3000000000},
		{"0.1m", "", "sidecar", "", 200100000, 200100000},
		{"0.1m", "", "sidecar", "3", 3000000000, 3000000000},
		{"0.1m", "10m", "init", "", 210000000, 210000000},
		{"0.1m", "10m", "init", "3", 3010000000, 3010000000},
		{"0.1m", "10m", "sidecar", "", 210100000, 210100000},
		{"0.1m", "10m", "sidecar", "3", 3010000000, 3010000000},
		{"100m", "", "init", "", 200000000, 200000000},
		{"100m", "", "init", "3", 3000000000, 3000000000},
		{"100m", "", "sidecar", "", 300000000, 300000000},
		{"100m", "", "sidecar", "3", 3000000000, 3000000000},
		{"100m", "10m", "init", "", 210000000, 210000000},
		{"100m", "10m", "init", "3", 3010000000, 3010000000},
		{"100m", "10m", "sidecar", "", 310000000, 310000000},
		{"100m", "10m", "sidecar", "3", 3010000000, 3010000000},
		{"2", "", "init", "", 2000000000, 2000000000},
		{"2", "", "init", "3", 3000000000, 3000000000},
		{"2", "", "sidecar", "", 2200000000, 2200000000},
		{"2", "", "sidecar", "3", 3000000000, 3000000000},
		{"2", "10m", "init", "", 2010000000, 2010000000},
		{"2", "10m", "init", "3", 3010000000, 3010000000},
		{"2", "10m", "sidecar", "", 2210000000, 2210000000},
		{"2", "10m", "sidecar", "3", 3010000000, 3010000000},
		{"1k", "", "init", "", 1000000000000, 1000000000000},
		{"1k", "", "init", "3", 3000000000, 3000000000},
		{"1k", "", "sidecar", "", 1000200000000, 1000200000000},
		{"1k", "", "sidecar", "3", 3000000000, 3000000000},
		{"1k", "10m", "init", "", 1000010000000, 1000010000000},
		{"1k", "10m", "init", "3", 3010000000, 3010000000},
		{"1k", "10m", "sidecar", "", 1000210000000, 1000210000000},
		{"1k", "10m", "sidecar", "3", 3010000000, 3010000000},
	} {
		p := PodCapacity{SpecKnown: true, Overhead: cpuOf(tc.overhead), Containers: []ContainerResources{{Name: "app", Kind: ContainerApp, Requests: cpuOf(tc.regular), Limits: cpuOf(tc.regular)}}}
		if tc.regular != "" && tc.regular != "0" {
			kind := ContainerInit
			if tc.kind == "sidecar" {
				kind = ContainerSidecar
			}
			p.Containers = append(p.Containers, ContainerResources{Name: "init", Kind: kind, Requests: cpuOf("200m"), Limits: cpuOf("200m")})
		}
		if tc.podLevel != "" {
			p.PodRequests, p.PodLimits = cpuOf(tc.podLevel), cpuOf(tc.podLevel)
		}
		r := p.Reservation()
		if r.Request[CapacityCPU].Value != tc.requests || r.Limit[CapacityCPU].Value != tc.limits {
			t.Errorf("%+v: requests %d limits %d", tc, r.Request[CapacityCPU].Value, r.Limit[CapacityCPU].Value)
		}
	}
}
