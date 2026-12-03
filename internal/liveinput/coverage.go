package liveinput

import (
	"time"

	"github.com/vynazevedo/lazykube/internal/appdiag"
	"github.com/vynazevedo/lazykube/internal/data"
	"github.com/vynazevedo/lazykube/internal/netpath"
)

const ListOnlyTTL = 60 * time.Second

type Disabled int

const (
	Enabled Disabled = iota
	DisabledByPolicy
	DisabledInThisVersion
)

type Reason string

const (
	ReasonNone          Reason = ""
	ReasonPolicy        Reason = "não lido por política"
	ReasonVersion       Reason = "fonte não lida nesta versão"
	ReasonOrigin        Reason = "fonte desligada na origem"
	ReasonGeneration    Reason = "leitura de outra geração"
	ReasonUnsubscribed  Reason = "fonte não assinada"
	ReasonTruncated     Reason = "lista cortada no limite"
	ReasonCursor        Reason = "leitura incompleta, cursor pendente"
	ReasonWork          Reason = "lista não lida inteira por limite de trabalho"
	ReasonListExpired   Reason = "leitura pontual vencida"
	ReasonNoMonotonic   Reason = "horário da leitura sem relógio monotônico"
	ReasonPartial       Reason = "lista parcial"
	ReasonDenied        Reason = "sem permissão"
	ReasonUnsupported   Reason = "lista não oferecida pelo cluster"
	ReasonUnavailable   Reason = "fonte indisponível neste app"
	ReasonCollecting    Reason = "coletando"
	ReasonStale         Reason = "desatualizada"
	ReasonUnknown       Reason = "estado desconhecido"
	ReasonCatalogAbsent Reason = "recurso ausente no catálogo"
	ReasonCatalogDenied Reason = "recurso negado no catálogo"
)

type Observation struct {
	Disabled     Disabled
	Subscribed   bool
	Coverage     data.Coverage
	Truncated    bool
	Continue     string
	WorkCut      bool
	Availability data.ResourceAvailability
	Generation   uint64
	ListedAt     time.Time
}

type Verdict struct {
	Coverage appdiag.Coverage
	Set      netpath.SetState
	Reason   Reason
}

func (v Verdict) NetworkSet(rows []data.ResourceRow) netpath.Set {
	s := netpath.Set{State: v.Set, Current: appdiag.Current(v.Coverage)}
	if s.CurrentRows() {
		s.Rows = rows
	}
	return s
}

func unknown(r Reason) Verdict {
	return Verdict{Coverage: appdiag.CoverageUnknown, Set: netpath.SetUnknown, Reason: r}
}

func monotonic(t time.Time) bool {
	return t != t.Round(0)
}

func Classify(o Observation, generation uint64, now time.Time) Verdict {
	switch o.Disabled {
	case Enabled:
	case DisabledByPolicy:
		return Verdict{Coverage: appdiag.CoverageDisabled, Set: netpath.SetUnknown, Reason: ReasonPolicy}
	case DisabledInThisVersion:
		return Verdict{Coverage: appdiag.CoverageDisabled, Set: netpath.SetUnknown, Reason: ReasonVersion}
	default:
		return unknown(ReasonUnknown)
	}
	if o.Generation != generation {
		return Verdict{Coverage: appdiag.CoverageStale, Set: netpath.SetUnknown, Reason: ReasonGeneration}
	}
	if r := incomplete(o); r != ReasonNone {
		return cut(o, r, now)
	}
	if !o.Subscribed {
		switch o.Availability {
		case data.ResourceAbsent:
			return Verdict{Coverage: appdiag.CoverageNotServed, Set: netpath.SetAbsent, Reason: ReasonCatalogAbsent}
		case data.ResourceDenied:
			return Verdict{Coverage: appdiag.CoverageDenied, Set: netpath.SetDenied, Reason: ReasonCatalogDenied}
		}
		return unknown(ReasonUnsubscribed)
	}
	switch o.Coverage.State {
	case data.CoverageComplete:
		return Verdict{Coverage: appdiag.CoverageComplete, Set: netpath.SetKnown}
	case data.CoverageListOnly:
		return listOnly(o.ListedAt, now)
	case data.CoveragePartial:
		return Verdict{Coverage: appdiag.CoveragePartial, Set: netpath.SetUnknown, Reason: ReasonPartial}
	case data.CoverageDenied:
		return Verdict{Coverage: appdiag.CoverageDenied, Set: netpath.SetDenied, Reason: ReasonDenied}
	case data.CoverageUnsupported:
		return Verdict{Coverage: appdiag.CoverageNotServed, Set: netpath.SetUnknown, Reason: ReasonUnsupported}
	case data.CoverageUnavailable:
		return unknown(ReasonUnavailable)
	case data.CoverageCollecting:
		return Verdict{Coverage: appdiag.CoverageCollecting, Set: netpath.SetUnknown, Reason: ReasonCollecting}
	case data.CoverageStale:
		return Verdict{Coverage: appdiag.CoverageStale, Set: netpath.SetUnknown, Reason: ReasonStale}
	case data.CoverageDisabled:
		return Verdict{Coverage: appdiag.CoverageDisabled, Set: netpath.SetUnknown, Reason: ReasonOrigin}
	}
	return unknown(ReasonUnknown)
}

func cut(o Observation, r Reason, now time.Time) Verdict {
	if !o.Subscribed {
		return unknown(r)
	}
	switch o.Coverage.State {
	case data.CoverageListOnly:
		if v := listOnly(o.ListedAt, now); !appdiag.Current(v.Coverage) {
			return v
		}
	case data.CoverageComplete, data.CoveragePartial:
	default:
		return unknown(r)
	}
	return Verdict{Coverage: appdiag.CoveragePartial, Set: netpath.SetUnknown, Reason: r}
}

func incomplete(o Observation) Reason {
	switch {
	case o.WorkCut:
		return ReasonWork
	case o.Truncated:
		return ReasonTruncated
	case o.Continue != "":
		return ReasonCursor
	}
	return ReasonNone
}

func listOnly(listedAt, now time.Time) Verdict {
	stale := Verdict{Coverage: appdiag.CoverageStale, Set: netpath.SetUnknown, Reason: ReasonListExpired}
	if listedAt.IsZero() {
		return stale
	}
	if !monotonic(listedAt) || !monotonic(now) {
		stale.Reason = ReasonNoMonotonic
		return stale
	}
	if age := now.Sub(listedAt); age < 0 || age >= ListOnlyTTL {
		return stale
	}
	return Verdict{Coverage: appdiag.CoverageComplete, Set: netpath.SetKnown}
}
