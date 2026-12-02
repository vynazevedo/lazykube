package data

import (
	"math"
	"math/rand/v2"
	"reflect"
	"testing"
)

func injectUnknown(v reflect.Value, payload func() int64) int {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			return injectUnknown(v.Elem(), payload)
		}
	case reflect.Slice, reflect.Array:
		n := 0
		for i := range v.Len() {
			n += injectUnknown(v.Index(i), payload)
		}
		return n
	case reflect.Struct:
		if v.Type() == reflect.TypeFor[Amount]() {
			if v.FieldByName("Known").Bool() {
				return 0
			}
			v.FieldByName("Value").SetInt(payload())
			return 1
		}
		n := 0
		for i := range v.NumField() {
			if f := v.Field(i); f.CanSet() {
				n += injectUnknown(f, payload)
			}
		}
		return n
	}
	return 0
}

func unknownFixtures() map[string]func() CapacitySnapshot {
	sparse := func() CapacitySnapshot {
		s := completeFixture()
		s.Nodes[0].PodsCapacity = Amount{}
		s.Nodes[0].Allocatable.Memory = Amount{}
		s.Nodes[1].Usage.Usage.CPU = Amount{}
		s.Pods[0].Overhead = Resources{CPU: AmountOf(cores(0.01))}
		s.Pods[1].PodRequests = Resources{Memory: AmountOf(bytesPerGi)}
		s.Pods[1].PodLimits = Resources{Memory: AmountOf(bytesPerGi)}
		s.Pods[2].Containers = append(s.Pods[2].Containers, initC("setup", cpu(100), Resources{}), sidecar("proxy", Resources{}, mem(64)))
		s.Pods[3].Usage.Containers[0].Usage.Memory = Amount{}
		return s
	}
	return map[string]func() CapacitySnapshot{
		"spec":                          specFixture,
		"every field unknown somewhere": sparse,
		"copies that differ only in unknown fields": func() CapacitySnapshot {
			s := sparse()
			for _, i := range []int{2, 3} {
				c := s.Pods[i]
				c.Containers = append([]ContainerResources(nil), c.Containers...)
				u := *c.Usage
				u.Containers = append([]ContainerUsage(nil), u.Containers...)
				c.Usage = &u
				s.Pods = append(s.Pods, c)
			}
			for i := range s.Nodes {
				n := s.Nodes[i]
				u := *n.Usage
				n.Usage = &u
				s.Nodes = append(s.Nodes, n)
			}
			return s
		},
		"pending and terminal pods": func() CapacitySnapshot {
			s := completeFixture()
			s.Pods[0].NodeName = ""
			s.Pods[2].Phase = PodPhaseSucceeded
			return s
		},
	}
}

func TestCapacityUnknownPayloadNeverChangesAResult(t *testing.T) {
	rng := rand.New(rand.NewPCG(2026, 12))
	edges := []int64{math.MaxInt64, math.MinInt64, -1, 1, 123456789, nanoPerCore, bytesPerGi}
	payload := func() int64 {
		if rng.IntN(3) == 0 {
			return edges[rng.IntN(len(edges))]
		}
		return rng.Int64() - math.MaxInt64/2
	}
	zero := func() int64 { return 0 }
	filters := [][]string{nil, {"apps"}}
	injected := 0
	for name, build := range unknownFixtures() {
		for _, filter := range filters {
			want := AggregateCapacity(build(), filter, capacityNow)
			for round := range 200 {
				s, twin := build(), build()
				seed := rng.Uint64()
				same := rand.New(rand.NewPCG(seed, 1))
				n := injectUnknown(reflect.ValueOf(&s), func() int64 { return int64(same.Uint64()) })
				same = rand.New(rand.NewPCG(seed, 1))
				injectUnknown(reflect.ValueOf(&twin), func() int64 { return int64(same.Uint64()) })
				if n == 0 {
					t.Fatalf("%s: no unknown field to inject", name)
				}
				injected += n
				if got := AggregateCapacity(s, filter, capacityNow); !reflect.DeepEqual(got, want) {
					t.Fatalf("%s filter %v round %d: an unknown payload changed the view\ngot  %+v\nwant %+v", name, filter, round, got, want)
				}
				if !reflect.DeepEqual(s, twin) {
					t.Fatalf("%s round %d: the aggregation never writes into its input", name, round)
				}
				injectUnknown(reflect.ValueOf(&s), payload)
				for i, p := range s.Pods {
					base := build().Pods[i]
					injectUnknown(reflect.ValueOf(&base), zero)
					if got, want := p.Reservation(), base.Reservation(); got != want {
						t.Fatalf("%s pod %s: reservation %+v, want %+v", name, p.UID, got, want)
					}
				}
			}
		}
	}
	for _, res := range CapacityResources {
		for name, p := range map[string]PodCapacity{
			"unknown request":   {SpecKnown: true, Containers: []ContainerResources{app("a", Resources{}, Resources{})}},
			"unknown overhead":  {SpecKnown: true, Containers: []ContainerResources{app("a", res2(res, 1), res2(res, 1))}},
			"unknown pod-level": {SpecKnown: true, Containers: []ContainerResources{app("a", res2(res, 1), Resources{})}},
		} {
			want := p.Reservation()
			for _, v := range edges {
				q := p
				q.Containers = append([]ContainerResources(nil), p.Containers...)
				injectUnknown(reflect.ValueOf(&q), func() int64 { return v })
				if got := q.Reservation(); got != want {
					t.Errorf("%v %s payload %d: %+v, want %+v", res, name, v, got, want)
				}
			}
		}
	}
	t.Logf("%d unknown fields injected", injected)
}

func res2(res CapacityResource, units int64) Resources {
	var r Resources
	if res == CapacityCPU {
		r.CPU = AmountOf(units * nanoPerCore)
	} else {
		r.Memory = AmountOf(units * bytesPerGi)
	}
	return r
}

func TestCapacityUnknownPayloadFromTheReview(t *testing.T) {
	for _, res := range CapacityResources {
		dirty := Resources{CPU: Amount{Value: 123456789}, Memory: Amount{Value: 123456789}}
		p := PodCapacity{SpecKnown: true, Containers: []ContainerResources{app("a", dirty, dirty)}}
		if r := p.Reservation().Request[res]; r.Value != 0 || r.Declared || r.Missing != 1 {
			t.Errorf("%v: an unknown request reserves nothing: %+v", res, r)
		}
		p = PodCapacity{SpecKnown: true, Overhead: dirty, Containers: []ContainerResources{app("a", res2(res, 1), res2(res, 1))}}
		if r := p.Reservation().Request[res]; r.Value != res2(res, 1).Get(res).Value {
			t.Errorf("%v: an unknown overhead adds nothing: %+v", res, r)
		}
	}
	s := specFixture()
	s.Nodes[0].PodsCapacity = Amount{Value: 500}
	if n := AggregateCapacity(s, nil, capacityNow).Nodes[1].PodsCapacity; n != (Amount{}) {
		t.Fatalf("an unknown pod capacity carries no payload: %+v", n)
	}
}
