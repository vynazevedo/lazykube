package data

type Reserved struct {
	Value         int64
	Known         bool
	Declared      bool
	Missing       int
	Complete      bool
	ResizePending bool
}

type PodReservation struct {
	Requests Resources
	Limits   Resources
	Request  [2]Reserved
	Limit    [2]Reserved
}

func (r *Resources) set(res CapacityResource, a Amount) {
	if res == CapacityCPU {
		r.CPU = a
		return
	}
	r.Memory = a
}

func (p PodCapacity) Reservation() PodReservation {
	var out PodReservation
	for _, res := range CapacityResources {
		out.Request[res] = p.effective(res, func(c ContainerResources) Amount { return c.Requests.Get(res) }, p.PodRequests.Get(res), false)
		out.Limit[res] = p.effective(res, func(c ContainerResources) Amount { return c.Limits.Get(res) }, p.PodLimits.Get(res), true)
		if r := out.Request[res]; r.Known {
			out.Requests.set(res, AmountOf(r.Value))
		}
		if l := out.Limit[res]; l.Known {
			out.Limits.set(res, AmountOf(l.Value))
		}
	}
	return out
}

func (p PodCapacity) effective(res CapacityResource, field func(ContainerResources) Amount, podLevel Amount, limit bool) Reserved {
	rejected := Reserved{ResizePending: p.ResizePending}
	r := rejected
	if !p.SpecKnown {
		return rejected
	}
	overhead := p.Overhead.Get(res)
	if overhead.Known && overhead.Value < 0 {
		return rejected
	}
	if podLevel.Known {
		if podLevel.Value < 0 {
			return rejected
		}
		v, ok := withOverhead(podLevel.Value, overhead.Value, limit)
		if !ok {
			return rejected
		}
		r.Value, r.Known, r.Declared, r.Complete = v, true, true, !p.ResizePending
		if limit && podLevel.Value == 0 {
			r.Declared, r.Missing, r.Complete = false, 1, false
		}
		return r
	}
	var regular, sidecars, inits int64
	for _, c := range p.Containers {
		if c.Kind == ContainerEphemeral {
			continue
		}
		a := field(c)
		if a.Known && a.Value < 0 {
			return rejected
		}
		if a.Known && (!limit || a.Value > 0) {
			r.Declared = true
		} else {
			r.Missing++
		}
		var ok bool
		switch c.Kind {
		case ContainerSidecar:
			if regular, ok = addChecked(regular, a.Value); !ok {
				return rejected
			}
			if sidecars, ok = addChecked(sidecars, a.Value); !ok {
				return rejected
			}
			inits = max(inits, sidecars)
		case ContainerInit:
			v, ok := addChecked(a.Value, sidecars)
			if !ok {
				return rejected
			}
			inits = max(inits, v)
		default:
			if regular, ok = addChecked(regular, a.Value); !ok {
				return rejected
			}
		}
	}
	v, ok := withOverhead(max(regular, inits), overhead.Value, limit)
	if !ok {
		return rejected
	}
	r.Value, r.Known = v, true
	r.Complete = !p.ResizePending && (!limit || r.Missing == 0)
	return r
}

func withOverhead(value, overhead int64, limit bool) (int64, bool) {
	if limit && value == 0 {
		return 0, true
	}
	return addChecked(value, overhead)
}
