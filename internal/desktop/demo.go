package desktop

import (
	"cmp"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/vynazevedo/lazykube/internal/data"
	"github.com/vynazevedo/lazykube/internal/draw"
)

const demoNodeUID = "demo-node"

func clean(s string) string {
	s = strings.TrimSpace(draw.Sanitize(data.Sanitize(s)))
	if utf8.RuneCountInString(s) <= maxText {
		return s
	}
	r := []rune(s)
	return string(r[:maxText-1]) + "…"
}

func demoOverview(d *data.Demo, now time.Time) Overview {
	s := d.Snapshot()
	o := Overview{
		Schema:     Schema,
		Mode:       ModeDemo,
		ReadOnly:   true,
		Context:    clean(s.Cluster.Context),
		Scope:      "todos os namespaces",
		Nodes:      s.Cluster.Nodes,
		Namespaces: s.Cluster.Namespaces,
		Pods:       s.Cluster.Pods,
	}
	o.PodHealth = podHealth(s.Pods)
	ready, total := 0, 0
	for _, dep := range s.Deployments {
		total++
		if dep.Desired > 0 && dep.Ready >= dep.Desired {
			ready++
		}
	}
	o.Deployments = Ratio{Ready: ready, Total: total, Tone: tone(ready == total, ToneOK, ToneWarn)}
	view := data.AggregateCapacity(demoCapacity(s, now), nil, now)
	o.Coverage = coverageText(view)
	for _, res := range data.CapacityResources {
		t := view.Cluster[res]
		o.Capacity = append(o.Capacity, CapacityRow{
			Resource:    resourceLabel(res),
			Requests:    clean(t.Requests.Text(res)),
			Limits:      clean(t.Limits.Text(res)),
			Allocatable: clean(t.Allocatable.Text(res)),
			RequestsOfA: clean(t.RequestsOfA.Text()),
			LimitsOfA:   clean(t.LimitsOfA.Text()),
			Tone:        capacityTone(t),
		})
	}
	o.Incidents, o.Omitted = incidents(s.Pods)
	o.Changes = changes(d, s.Pods)
	return o
}

func tone(ok bool, yes, no Tone) Tone {
	if ok {
		return yes
	}
	return no
}

func resourceLabel(res data.CapacityResource) string {
	if res == data.CapacityCPU {
		return "CPU"
	}
	return "Memória"
}

func podHealth(pods []data.Pod) []Count {
	var running, pending, failed, done int
	for _, p := range pods {
		switch p.Status {
		case data.StatusRunning:
			running++
		case data.StatusCompleted:
			done++
		case data.StatusFailed:
			failed++
		default:
			pending++
		}
	}
	return []Count{
		{Label: "Rodando", Value: running, Tone: ToneOK},
		{Label: "Pendentes", Value: pending, Tone: tone(pending == 0, ToneIdle, ToneWarn)},
		{Label: "Com falha", Value: failed, Tone: tone(failed == 0, ToneIdle, ToneBad)},
		{Label: "Concluídos", Value: done, Tone: ToneIdle},
	}
}

func severity(p data.Pod) int {
	switch {
	case p.Status == data.StatusFailed:
		return 3
	case p.Status == data.StatusPending || p.Status == data.StatusContainerCreating || p.Status == data.StatusUnknown:
		return 2
	case p.Restarts > 0 && p.Status == data.StatusRunning:
		return 1
	}
	return 0
}

func incidents(pods []data.Pod) ([]Incident, int) {
	var found []data.Pod
	for _, p := range pods {
		if severity(p) > 0 {
			found = append(found, p)
		}
	}
	slices.SortStableFunc(found, func(a, b data.Pod) int {
		if c := cmp.Compare(severity(b), severity(a)); c != 0 {
			return c
		}
		if c := cmp.Compare(b.Restarts, a.Restarts); c != 0 {
			return c
		}
		return cmp.Compare(a.Key(), b.Key())
	})
	omitted := max(0, len(found)-maxIncidents)
	found = found[:min(len(found), maxIncidents)]
	out := make([]Incident, 0, len(found))
	for _, p := range found {
		state := p.Status.String()
		if p.Reason != "" {
			state = p.Reason
		}
		out = append(out, Incident{
			Namespace: clean(p.Namespace),
			Name:      clean(p.Name),
			State:     clean(state),
			Restarts:  p.Restarts,
			Tone:      tone(severity(p) == 3, ToneBad, ToneWarn),
		})
	}
	return out, omitted
}

func ageSeconds(age string) int64 {
	if len(age) < 2 {
		return math.MaxInt64
	}
	n, err := strconv.ParseInt(age[:len(age)-1], 10, 64)
	if err != nil || n < 0 {
		return math.MaxInt64
	}
	unit := map[byte]int64{'s': 1, 'm': 60, 'h': 3600, 'd': 86400}[age[len(age)-1]]
	if unit == 0 || n > math.MaxInt64/unit {
		return math.MaxInt64
	}
	return n * unit
}

func changes(d *data.Demo, pods []data.Pod) []Change {
	var events []data.Event
	for _, p := range pods {
		events = append(events, d.Events(p.Key())...)
	}
	slices.SortStableFunc(events, func(a, b data.Event) int {
		if c := cmp.Compare(ageSeconds(a.Age), ageSeconds(b.Age)); c != 0 {
			return c
		}
		return cmp.Compare(a.UID, b.UID)
	})
	out := make([]Change, 0, min(len(events), maxChanges))
	for _, e := range events[:min(len(events), maxChanges)] {
		out = append(out, Change{
			Age:       clean(e.Age),
			Namespace: clean(e.Namespace),
			Object:    clean(e.Object),
			Reason:    clean(e.Reason),
			Count:     max(e.Count, 0),
			Tone:      tone(e.Type == "Warning", ToneWarn, ToneIdle),
		})
	}
	return out
}

func coverageText(v data.CapacityView) string {
	switch {
	case v.Global:
		return "inventário completo de nodes e pods"
	case v.PodsComplete:
		return "inventário de pods completo, visão parcial"
	}
	return "inventário parcial"
}

func capacityTone(t data.ResourceTotals) Tone {
	switch {
	case t.RequestsOfA.State != data.RatioComplete:
		return ToneIdle
	case t.RequestsOfA.Percent >= 90:
		return ToneBad
	case t.RequestsOfA.Percent >= 70:
		return ToneWarn
	}
	return ToneOK
}

func quantityBytes(s string) data.Amount {
	units := map[string]float64{"Gi": 1 << 30, "Mi": 1 << 20}
	for suffix, unit := range units {
		if v, ok := strings.CutSuffix(s, suffix); ok {
			f, err := strconv.ParseFloat(v, 64)
			if err != nil || !(f >= 0 && f*unit < math.MaxInt64) {
				return data.Amount{}
			}
			return data.AmountOf(int64(f * unit))
		}
	}
	return data.Amount{}
}

var demoPhases = map[string]data.PodPhase{
	"bilibili-raffle/bilibili-raffle-5d8f9c7b4-x2kqp": data.PodPhaseRunning,
	"bilibili-raffle/bilibili-live-7f6b8d9c5-mn4tz":   data.PodPhaseRunning,
	"lgo/lgo-7c5d97584-hq8wd":                         data.PodPhaseRunning,
	"ys-odoo/psql-6bc7744f9-r7zlc":                    data.PodPhaseRunning,
	"ys-odoo/odoo-7575bf6d8-9wjvk":                    data.PodPhaseRunning,
	"xcx/qiandao-1605400800-k8f2m":                    data.PodPhaseSucceeded,
	"xcx/lingqu-1605486000-4tq8n":                     data.PodPhaseSucceeded,
	"xcx/lingqu-1605489600-b7xsd":                     data.PodPhasePending,
	"kube-system/coredns-6799fbcd5-w9t4p":             data.PodPhaseRunning,
	"kube-system/metrics-server-67c658944b-lm2x":      data.PodPhaseRunning,
	"kube-system/traefik-f4564c4f4-zq7rn":             data.PodPhaseRunning,
	"kube-system/local-path-provisioner-84db5d-h4":    data.PodPhasePending,
	"kube-system/svclb-traefik-8c2f1-6n2vb":           data.PodPhaseRunning,
}

func demoPhase(p data.Pod) data.PodPhase {
	if phase, ok := demoPhases[p.Key()]; ok {
		return phase
	}
	return data.PodPhaseUnknown
}

func demoCapacity(s data.Snapshot, now time.Time) data.CapacitySnapshot {
	const nanoPerMilli, bytesPerMi = 1_000_000, 1 << 20
	snap := data.CapacitySnapshot{
		ObservedAt:    now,
		Scope:         data.CapacityScope{AllNamespaces: s.Cluster.Listed},
		NodeInventory: data.Coverage{State: data.CoverageComplete},
		PodInventory:  data.Coverage{State: data.CoverageComplete},
		NodeMetrics:   data.MetricsChannel{State: data.ChannelUnknown},
		PodMetrics:    data.MetricsChannel{State: data.ChannelUnknown},
		Nodes: []data.NodeCapacity{{
			UID:          demoNodeUID,
			Name:         s.Node.Name,
			Allocatable:  data.Resources{Memory: quantityBytes(s.Node.MemTotal)},
			PodsCapacity: data.AmountOf(int64(s.Node.PodCapacity)),
			Ready:        data.NodeConditionTrue,
		}},
	}
	for _, p := range s.Pods {
		snap.Pods = append(snap.Pods, data.PodCapacity{
			UID:       p.UID,
			Namespace: p.Namespace,
			Name:      p.Name,
			NodeName:  p.Node,
			Phase:     demoPhase(p),
			SpecKnown: true,
			Containers: []data.ContainerResources{{
				Name:     "app",
				Kind:     data.ContainerApp,
				Requests: data.Resources{CPU: data.AmountOf(int64(p.CPURequest) * nanoPerMilli), Memory: data.AmountOf(int64(p.MemRequest) * bytesPerMi)},
				Limits:   data.Resources{CPU: data.AmountOf(int64(p.CPULimit) * nanoPerMilli), Memory: data.AmountOf(int64(p.MemLimit) * bytesPerMi)},
			}},
		})
	}
	return snap
}
