package liveinput

import (
	"context"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/vynazevedo/lazykube/internal/appdiag"
	"github.com/vynazevedo/lazykube/internal/data"
	"github.com/vynazevedo/lazykube/internal/netgraph"
	"github.com/vynazevedo/lazykube/internal/netpath"
)

var states = []data.CoverageState{data.CoverageCollecting, data.CoverageComplete, data.CoveragePartial, data.CoverageDenied, data.CoverageUnavailable, data.CoverageStale, data.CoverageUnsupported, data.CoverageDisabled, data.CoverageListOnly, "", "algo novo"}

var availabilities = []data.ResourceAvailability{data.ResourceServed, data.ResourceDenied, data.ResourceAbsent, data.ResourcePartial, data.ResourceUnknown, ""}

func fresh(state data.CoverageState) Observation {
	return Observation{Subscribed: true, Coverage: data.Coverage{State: state}, Generation: 7}
}

func TestClassifyTable(t *testing.T) {
	now := time.Now()
	type want struct {
		cov    appdiag.Coverage
		set    netpath.SetState
		reason Reason
	}
	for name, c := range map[string]struct {
		o    Observation
		want want
	}{
		"completo":            {fresh(data.CoverageComplete), want{appdiag.CoverageComplete, netpath.SetKnown, ReasonNone}},
		"completo truncado":   {func() Observation { o := fresh(data.CoverageComplete); o.Truncated = true; return o }(), want{appdiag.CoveragePartial, netpath.SetUnknown, ReasonTruncated}},
		"completo com cursor": {func() Observation { o := fresh(data.CoverageComplete); o.Continue = "x"; return o }(), want{appdiag.CoveragePartial, netpath.SetUnknown, ReasonCursor}},
		"completo cortado":    {func() Observation { o := fresh(data.CoverageComplete); o.WorkCut = true; return o }(), want{appdiag.CoveragePartial, netpath.SetUnknown, ReasonWork}},
		"pontual recente":     {func() Observation { o := fresh(data.CoverageListOnly); o.ListedAt = now.Add(-time.Second); return o }(), want{appdiag.CoverageComplete, netpath.SetKnown, ReasonNone}},
		"pontual vencida":     {func() Observation { o := fresh(data.CoverageListOnly); o.ListedAt = now.Add(-ListOnlyTTL); return o }(), want{appdiag.CoverageStale, netpath.SetUnknown, ReasonListExpired}},
		"pontual sem horário": {fresh(data.CoverageListOnly), want{appdiag.CoverageStale, netpath.SetUnknown, ReasonListExpired}},
		"pontual truncada":    {func() Observation { o := fresh(data.CoverageListOnly); o.ListedAt = now; o.Truncated = true; return o }(), want{appdiag.CoveragePartial, netpath.SetUnknown, ReasonTruncated}},
		"pontual cortada":     {func() Observation { o := fresh(data.CoverageListOnly); o.ListedAt = now; o.WorkCut = true; return o }(), want{appdiag.CoveragePartial, netpath.SetUnknown, ReasonWork}},
		"parcial":             {fresh(data.CoveragePartial), want{appdiag.CoveragePartial, netpath.SetUnknown, ReasonPartial}},
		"negado":              {fresh(data.CoverageDenied), want{appdiag.CoverageDenied, netpath.SetDenied, ReasonDenied}},
		"indisponível":        {fresh(data.CoverageUnavailable), want{appdiag.CoverageNotServed, netpath.SetUnknown, ReasonNotServed}},
		"indisponível e ausente": {func() Observation {
			o := fresh(data.CoverageUnavailable)
			o.Availability = data.ResourceAbsent
			return o
		}(), want{appdiag.CoverageNotServed, netpath.SetAbsent, ReasonNotServed}},
		"não suportado":          {fresh(data.CoverageUnsupported), want{appdiag.CoverageNotServed, netpath.SetUnknown, ReasonNotServed}},
		"coletando":              {fresh(data.CoverageCollecting), want{appdiag.CoverageCollecting, netpath.SetUnknown, ReasonCollecting}},
		"obsoleto":               {fresh(data.CoverageStale), want{appdiag.CoverageStale, netpath.SetUnknown, ReasonStale}},
		"desligado na origem":    {fresh(data.CoverageDisabled), want{appdiag.CoverageDisabled, netpath.SetUnknown, ReasonOrigin}},
		"sem estado":             {fresh(""), want{appdiag.CoverageUnknown, netpath.SetUnknown, ReasonUnknown}},
		"estado novo":            {fresh("algo novo"), want{appdiag.CoverageUnknown, netpath.SetUnknown, ReasonUnknown}},
		"política":               {Observation{Disabled: DisabledByPolicy, Subscribed: true, Coverage: data.Coverage{State: data.CoverageComplete}, Generation: 7}, want{appdiag.CoverageDisabled, netpath.SetUnknown, ReasonPolicy}},
		"versão":                 {Observation{Disabled: DisabledInThisVersion, Generation: 7}, want{appdiag.CoverageDisabled, netpath.SetUnknown, ReasonVersion}},
		"desligado fora do enum": {Observation{Disabled: Disabled(9), Subscribed: true, Coverage: data.Coverage{State: data.CoverageComplete}, Generation: 7}, want{appdiag.CoverageUnknown, netpath.SetUnknown, ReasonUnknown}},
		"outra geração":          {func() Observation { o := fresh(data.CoverageComplete); o.Generation = 6; return o }(), want{appdiag.CoverageStale, netpath.SetUnknown, ReasonGeneration}},
		"sem assinatura":         {Observation{Generation: 7, Availability: data.ResourceServed}, want{appdiag.CoverageUnknown, netpath.SetUnknown, ReasonUnsubscribed}},
		"catálogo ausente":       {Observation{Generation: 7, Availability: data.ResourceAbsent}, want{appdiag.CoverageNotServed, netpath.SetAbsent, ReasonCatalogAbsent}},
		"catálogo negado":        {Observation{Generation: 7, Availability: data.ResourceDenied}, want{appdiag.CoverageDenied, netpath.SetDenied, ReasonCatalogDenied}},
		"catálogo parcial":       {Observation{Generation: 7, Availability: data.ResourcePartial}, want{appdiag.CoverageUnknown, netpath.SetUnknown, ReasonUnsubscribed}},
	} {
		got := Classify(c.o, 7, now)
		if got != (Verdict{c.want.cov, c.want.set, c.want.reason}) {
			t.Fatalf("%s: %+v", name, got)
		}
	}
}

func TestListOnlyTTLBoundaries(t *testing.T) {
	listed := time.Now()
	o := fresh(data.CoverageListOnly)
	o.ListedAt = listed
	for _, c := range []struct {
		now  time.Time
		want appdiag.Coverage
	}{
		{listed, appdiag.CoverageComplete},
		{listed.Add(ListOnlyTTL - time.Millisecond), appdiag.CoverageComplete},
		{listed.Add(ListOnlyTTL - time.Nanosecond), appdiag.CoverageComplete},
		{listed.Add(ListOnlyTTL), appdiag.CoverageStale},
		{listed.Add(time.Hour), appdiag.CoverageStale},
		{listed.Add(-time.Nanosecond), appdiag.CoverageStale},
	} {
		if got := Classify(o, 7, c.now); got.Coverage != c.want {
			t.Fatalf("%v depois: %+v", c.now.Sub(listed), got)
		}
	}
	if ListOnlyTTL != 60*time.Second {
		t.Fatal(ListOnlyTTL)
	}
}

func TestListOnlyNeedsMonotonicClocks(t *testing.T) {
	listed := time.Now()
	o := fresh(data.CoverageListOnly)
	o.ListedAt = listed.Round(0)
	if got := Classify(o, 7, listed.Add(time.Second)); got.Coverage != appdiag.CoverageStale || got.Reason != ReasonNoMonotonic {
		t.Fatalf("horário de parede aceito na leitura: %+v", got)
	}
	o.ListedAt = listed
	if got := Classify(o, 7, listed.Add(time.Second).Round(0)); got.Coverage != appdiag.CoverageStale || got.Reason != ReasonNoMonotonic {
		t.Fatalf("horário de parede aceito no agora: %+v", got)
	}
}

func TestGenerationInvalidatesEvenAFreshList(t *testing.T) {
	now := time.Now()
	o := fresh(data.CoverageListOnly)
	o.ListedAt = now
	if got := Classify(o, 8, now); got.Coverage != appdiag.CoverageStale || got.Set != netpath.SetUnknown || got.Reason != ReasonGeneration {
		t.Fatalf("leitura de outra geração usada: %+v", got)
	}
}

func randomObservation(r *rand.Rand, now time.Time) Observation {
	pick := func(n int) int { return r.IntN(n) }
	o := Observation{
		Disabled:     Disabled(pick(4)),
		Subscribed:   pick(4) != 0,
		Coverage:     data.Coverage{State: states[pick(len(states))]},
		Truncated:    pick(4) == 0,
		WorkCut:      pick(5) == 0,
		Availability: availabilities[pick(len(availabilities))],
		Generation:   uint64(6 + pick(3)),
	}
	if pick(3) == 0 {
		o.Continue = "c"
	}
	switch pick(4) {
	case 0:
		o.ListedAt = now.Add(-time.Duration(r.Int64N(int64(2 * ListOnlyTTL))))
	case 1:
		o.ListedAt = now.Add(-time.Duration(r.Int64N(int64(2 * ListOnlyTTL)))).Round(0)
	case 2:
		o.ListedAt = now.Add(time.Duration(r.Int64N(int64(time.Second))))
	}
	return o
}

func TestOnlyAWholeFreshListIsComplete(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 9))
	now := time.Now()
	for range 200000 {
		o := randomObservation(r, now)
		v := Classify(o, 7, now)
		whole := o.Disabled == Enabled && o.Subscribed && o.Generation == 7 && !o.Truncated && !o.WorkCut && o.Continue == ""
		fresh := o.Coverage.State == data.CoverageComplete || o.Coverage.State == data.CoverageListOnly && !o.ListedAt.IsZero() && monotonic(o.ListedAt) && now.Sub(o.ListedAt) >= 0 && now.Sub(o.ListedAt) < ListOnlyTTL
		if (v.Coverage == appdiag.CoverageComplete) != (whole && fresh) {
			t.Fatalf("completo sem prova ou prova perdida: %+v -> %+v", o, v)
		}
		if (v.Set == netpath.SetKnown) != (v.Coverage == appdiag.CoverageComplete) {
			t.Fatalf("conjunto conhecido sem cobertura completa: %+v -> %+v", o, v)
		}
		if v.Set == netpath.SetAbsent && o.Availability != data.ResourceAbsent {
			t.Fatalf("ausência sem o catálogo dizer ausente: %+v -> %+v", o, v)
		}
		if (v.Set == netpath.SetDenied) != (v.Coverage == appdiag.CoverageDenied) {
			t.Fatalf("negado divergente: %+v -> %+v", o, v)
		}
		if o.Disabled != Enabled && v.Coverage != appdiag.CoverageDisabled && v.Coverage != appdiag.CoverageUnknown {
			t.Fatalf("fonte desligada lida: %+v -> %+v", o, v)
		}
		if (v.Reason == ReasonNone) != (v.Coverage == appdiag.CoverageComplete) {
			t.Fatalf("motivo incoerente: %+v -> %+v", o, v)
		}
		if v.Coverage < appdiag.CoverageUnknown || v.Coverage > appdiag.CoverageDisabled {
			t.Fatalf("cobertura fora do enum: %+v", v)
		}
	}
}

type page struct{ p data.ResourcePage }

func (p page) Page(string, int) data.ResourcePage { return p.p }
func (page) Changes() <-chan struct{}             { return nil }
func (page) Refresh()                             {}
func (page) Cancel()                              {}

func TestAgreesWithTheTerminalOutsideListOnly(t *testing.T) {
	now := time.Now()
	for _, state := range states {
		if state == data.CoverageListOnly {
			continue
		}
		for _, truncated := range []bool{false, true} {
			pg := data.ResourcePage{Coverage: data.Coverage{State: state}, Truncated: truncated}
			set, _, _ := netgraph.Source{Handle: page{pg}}.Read(context.Background())
			o := fresh(state)
			o.Truncated = truncated
			if v := Classify(o, 7, now); v.Set != set.State {
				t.Fatalf("%q truncado=%v: desktop %v, terminal %v", state, truncated, v.Set, set.State)
			}
		}
	}
	for _, a := range availabilities {
		for _, loading := range []bool{false, true} {
			if loading {
				continue
			}
			term := netgraph.Unsubscribed(false, a)
			if v := Classify(Observation{Generation: 7, Availability: a}, 7, now); v.Set != term.State {
				t.Fatalf("catálogo %q: desktop %v, terminal %v", a, v.Set, term.State)
			}
		}
	}
}
