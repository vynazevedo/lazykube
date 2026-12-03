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
		"indisponível":        {fresh(data.CoverageUnavailable), want{appdiag.CoverageUnknown, netpath.SetUnknown, ReasonUnavailable}},
		"indisponível e ausente": {func() Observation {
			o := fresh(data.CoverageUnavailable)
			o.Availability = data.ResourceAbsent
			return o
		}(), want{appdiag.CoverageUnknown, netpath.SetUnknown, ReasonUnavailable}},
		"não suportado":          {fresh(data.CoverageUnsupported), want{appdiag.CoverageNotServed, netpath.SetUnknown, ReasonUnsupported}},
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
	for _, c := range []func(*Observation){func(o *Observation) { o.WorkCut = true }, func(o *Observation) { o.Truncated = true }, func(o *Observation) { o.Continue = "c" }} {
		cutOld := o
		c(&cutOld)
		if got := Classify(cutOld, 8, now); got.Coverage != appdiag.CoverageStale || got.Set != netpath.SetUnknown || got.Reason != ReasonGeneration {
			t.Fatalf("geração deve preceder o corte: %+v", got)
		}
	}
}

func TestVigiaUnavailableIsNotProofNotServed(t *testing.T) {
	for _, reason := range []string{"session closed", "resource client unavailable", "subscription canceled", "cache subscription unavailable", "resource or scope unavailable; refresh discovery"} {
		for _, a := range availabilities {
			o := Observation{Subscribed: true, Generation: 7, Coverage: data.Coverage{State: data.CoverageUnavailable, Reason: reason}, Availability: a}
			if v := Classify(o, 7, time.Now()); v != unknown(ReasonUnavailable) {
				t.Fatalf("%q com catálogo %q: %+v", reason, a, v)
			}
		}
	}
}

func TestVigiaCutNeverReturnsAbsent(t *testing.T) {
	o := Observation{Subscribed: true, Generation: 7, Coverage: data.Coverage{State: data.CoverageUnavailable}, Availability: data.ResourceAbsent, WorkCut: true}
	if v := Classify(o, 7, time.Now()); v.Set != netpath.SetUnknown || v.Coverage != appdiag.CoverageUnknown || v.Reason != ReasonWork {
		t.Fatalf("corte concluiu ausência: %+v", v)
	}
}

func TestCutPrecedesEveryStateAndCatalog(t *testing.T) {
	now := time.Now()
	cuts := map[Reason]func(*Observation){
		ReasonWork:      func(o *Observation) { o.WorkCut = true },
		ReasonTruncated: func(o *Observation) { o.Truncated = true },
		ReasonCursor:    func(o *Observation) { o.Continue = "c" },
	}
	for want, apply := range cuts {
		for _, subscribed := range []bool{false, true} {
			for _, state := range states {
				for _, a := range availabilities {
					o := Observation{Subscribed: subscribed, Generation: 7, Coverage: data.Coverage{State: state}, Availability: a, ListedAt: now}
					apply(&o)
					v := Classify(o, 7, now)
					if v.Set != netpath.SetUnknown || v.Reason != want {
						t.Fatalf("%s assinada=%v %q %q: %+v", want, subscribed, state, a, v)
					}
					listed := subscribed && (state == data.CoverageComplete || state == data.CoverageListOnly || state == data.CoveragePartial)
					if listed && v.Coverage != appdiag.CoveragePartial || !listed && v.Coverage != appdiag.CoverageUnknown {
						t.Fatalf("%s assinada=%v %q %q: %+v", want, subscribed, state, a, v)
					}
				}
			}
		}
	}
}

func TestCutOrder(t *testing.T) {
	o := fresh(data.CoverageComplete)
	o.WorkCut, o.Truncated, o.Continue = true, true, "c"
	if v := Classify(o, 7, time.Now()); v.Reason != ReasonWork {
		t.Fatal(v)
	}
	o.WorkCut = false
	if v := Classify(o, 7, time.Now()); v.Reason != ReasonTruncated {
		t.Fatal(v)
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
		clean := o.Disabled == Enabled && o.Generation == 7 && !o.Truncated && !o.WorkCut && o.Continue == ""
		catalog := clean && !o.Subscribed
		listed := clean && o.Subscribed
		if (v.Set == netpath.SetAbsent) != (catalog && o.Availability == data.ResourceAbsent) {
			t.Fatalf("ausência sem prova própria do catálogo ou com corte: %+v -> %+v", o, v)
		}
		if (v.Coverage == appdiag.CoverageNotServed) != (catalog && o.Availability == data.ResourceAbsent || listed && o.Coverage.State == data.CoverageUnsupported) {
			t.Fatalf("não servido sem evidência própria: %+v -> %+v", o, v)
		}
		if (v.Coverage == appdiag.CoverageDenied) != (catalog && o.Availability == data.ResourceDenied || listed && o.Coverage.State == data.CoverageDenied) {
			t.Fatalf("negado sem evidência própria: %+v -> %+v", o, v)
		}
		if o.Coverage.State == data.CoverageUnavailable && o.Subscribed && (v.Coverage == appdiag.CoverageNotServed || v.Coverage == appdiag.CoverageDenied || v.Set != netpath.SetUnknown) {
			t.Fatalf("indisponível virou afirmação sobre o cluster: %+v -> %+v", o, v)
		}
		if !clean && v.Set != netpath.SetUnknown {
			t.Fatalf("conjunto concluído com corte, geração ou fonte desligada: %+v -> %+v", o, v)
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
			v := Classify(o, 7, now)
			if truncated && v.Set != netpath.SetUnknown || !truncated && v.Set != set.State {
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

func TestNetworkSetKeepsRowsOnlyForCurrentReads(t *testing.T) {
	rows := []data.ResourceRow{{Ref: data.ResourceMetadataRef{Name: "a", UID: "u", ResourceVersion: "1"}}}
	now := time.Now()
	for _, state := range states {
		for _, a := range availabilities {
			for _, subscribed := range []bool{false, true} {
				for _, truncated := range []bool{false, true} {
					o := fresh(state)
					o.Subscribed, o.Availability, o.Truncated = subscribed, a, truncated
					v := Classify(o, 7, now)
					s := v.NetworkSet(rows)
					current := appdiag.Current(v.Coverage)
					if s.State != v.Set || s.Current != current || (len(s.Rows) > 0) != (current && (v.Set == netpath.SetKnown || v.Set == netpath.SetUnknown)) {
						t.Fatalf("%q %q assinada=%v truncado=%v: %+v -> %+v", state, a, subscribed, truncated, v, s)
					}
				}
			}
		}
	}
	for _, v := range []Verdict{{Coverage: appdiag.CoverageComplete, Set: netpath.SetDenied}, {Coverage: appdiag.CoveragePartial, Set: netpath.SetAbsent}, {Coverage: appdiag.CoverageStale, Set: netpath.SetKnown}} {
		if s := v.NetworkSet(rows); s.Rows != nil && v.Set != netpath.SetKnown {
			t.Fatalf("veredito incoerente manteve linhas: %+v", v)
		}
	}
}

var cutters = map[Reason]func(*Observation){
	ReasonWork:      func(o *Observation) { o.WorkCut = true },
	ReasonTruncated: func(o *Observation) { o.Truncated = true },
	ReasonCursor:    func(o *Observation) { o.Continue = "c" },
}

func TestVigiaExpiredListOnlyNeverBecomesCurrentWhenCut(t *testing.T) {
	now := time.Now()
	rows := []data.ResourceRow{{Ref: data.ResourceMetadataRef{Name: "a", UID: "u", ResourceVersion: "1"}}}
	times := map[string]struct {
		at     time.Time
		reason Reason
	}{
		"vencida":        {now.Add(-2 * time.Minute), ReasonListExpired},
		"no limite":      {now.Add(-ListOnlyTTL), ReasonListExpired},
		"sem horario":    {time.Time{}, ReasonListExpired},
		"no futuro":      {now.Add(time.Second), ReasonListExpired},
		"sem monotonico": {now.Add(-time.Second).Round(0), ReasonNoMonotonic},
	}
	for want, apply := range cutters {
		for name, at := range times {
			o := fresh(data.CoverageListOnly)
			o.ListedAt = at.at
			apply(&o)
			v := Classify(o, 7, now)
			if appdiag.Current(v.Coverage) || v.Coverage != appdiag.CoverageStale || v.Reason != at.reason {
				t.Fatalf("%s %s: leitura vencida virou %+v", want, name, v)
			}
			if s := v.NetworkSet(rows); s.Rows != nil || s.CurrentRows() {
				t.Fatalf("%s %s: linhas vencidas mantidas %+v", want, name, s)
			}
		}
		recent := fresh(data.CoverageListOnly)
		recent.ListedAt = now.Add(-ListOnlyTTL + time.Millisecond)
		apply(&recent)
		if v := Classify(recent, 7, now); v.Coverage != appdiag.CoveragePartial || v.Reason != want || v.NetworkSet(rows).Rows == nil {
			t.Fatalf("%s: controle recente %+v", want, v)
		}
		other := recent
		other.Generation = 6
		if v := Classify(other, 7, now); v.Coverage != appdiag.CoverageStale || v.Reason != ReasonGeneration {
			t.Fatalf("%s: troca de geração %+v", want, v)
		}
		if v := Classify(recent, 7, now.Add(time.Minute)); appdiag.Current(v.Coverage) {
			t.Fatalf("%s: mesma leitura depois do prazo %+v", want, v)
		}
	}
}

func TestCutNeverRevivesANonCurrentRead(t *testing.T) {
	now := time.Now()
	listed := []time.Time{{}, now, now.Add(-time.Second), now.Add(-ListOnlyTTL), now.Add(-2 * time.Minute), now.Add(time.Second), now.Add(-time.Second).Round(0)}
	for _, state := range states {
		for _, a := range availabilities {
			for _, subscribed := range []bool{false, true} {
				for _, at := range listed {
					for _, gen := range []uint64{6, 7} {
						for _, disabled := range []Disabled{Enabled, DisabledByPolicy, Disabled(9)} {
							base := Observation{Subscribed: subscribed, Generation: gen, Coverage: data.Coverage{State: state}, Availability: a, ListedAt: at, Disabled: disabled}
							plain := Classify(base, 7, now)
							for reason, apply := range cutters {
								o := base
								apply(&o)
								v := Classify(o, 7, now)
								if !appdiag.Current(plain.Coverage) && appdiag.Current(v.Coverage) {
									t.Fatalf("%+v: corte %s reviveu %+v em %+v", base, reason, plain, v)
								}
								if appdiag.Current(v.Coverage) && (v.Coverage != appdiag.CoveragePartial || v.Reason != reason) {
									t.Fatalf("%+v: corte %s atual sem ressalva %+v", base, reason, v)
								}
								if v.Coverage == appdiag.CoverageComplete || v.Set == netpath.SetKnown || v.Set == netpath.SetAbsent {
									t.Fatalf("%+v: corte %s concluiu %+v", base, reason, v)
								}
							}
						}
					}
				}
			}
		}
	}
}
