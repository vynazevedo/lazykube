package netgraph

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"testing"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/vynazevedo/lazykube/internal/data"
	"github.com/vynazevedo/lazykube/internal/netpath"
)

var deployGVR = schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}

type pager struct {
	pages map[string]data.ResourcePage
	calls []string
	limit []int
}

func (p *pager) Page(cursor string, limit int) data.ResourcePage {
	p.calls = append(p.calls, cursor)
	p.limit = append(p.limit, limit)
	return p.pages[cursor]
}

func (p *pager) Changes() <-chan struct{} { return nil }
func (p *pager) Refresh()                 {}
func (p *pager) Cancel()                  {}

func complete(rows ...data.ResourceRow) *pager {
	return &pager{pages: map[string]data.ResourcePage{"": {Items: rows, Coverage: data.Coverage{State: data.CoverageComplete}}}}
}

func row(ns, name, uid string) data.ResourceRow {
	return data.ResourceRow{Ref: data.ResourceMetadataRef{Namespace: ns, Name: name, UID: uid}}
}

func TestLeavesFollowTheTargetKind(t *testing.T) {
	in := func(gvr schema.GroupVersionResource) Leaf { return Leaf{GVR: gvr, Namespace: "loja"} }
	wide := func(gvr schema.GroupVersionResource) Leaf { return Leaf{GVR: gvr, Cluster: true} }
	base := []Leaf{in(ServiceGVR), in(EndpointSliceGVR), in(IngressGVR), in(PodGVR), wide(IngressClassGVR)}
	for name, c := range map[string]struct {
		target Target
		want   []Leaf
	}{
		"pod":      {Target{Kind: netpath.TargetPod, GVR: PodGVR, Namespace: "loja", Name: "web"}, append(slices.Clone(base), wide(NodeGVR), in(NetPolicyGVR))},
		"workload": {Target{Kind: netpath.TargetWorkload, GVR: deployGVR, Namespace: "loja", Name: "web"}, append(slices.Clone(base), wide(NodeGVR), in(NetPolicyGVR), Leaf{GVR: deployGVR, Namespace: "loja", Name: "web"})},
		"service":  {Target{Kind: netpath.TargetService, GVR: ServiceGVR, Namespace: "loja", Name: "web"}, append(slices.Clone(base), wide(NodeGVR))},
		"ingress":  {Target{Kind: netpath.TargetIngress, GVR: IngressGVR, Namespace: "loja", Name: "web"}, slices.Clone(base)},
	} {
		if got := Leaves(c.target); !reflect.DeepEqual(got, c.want) {
			t.Fatalf("%s: %+v", name, got)
		}
	}
}

func TestUnsubscribedKeepsCatalogVerdict(t *testing.T) {
	for _, c := range []struct {
		loading bool
		avail   data.ResourceAvailability
		want    Source
	}{
		{true, data.ResourceDenied, Source{Loading: true}},
		{false, data.ResourceAbsent, Source{State: netpath.SetAbsent}},
		{false, data.ResourceDenied, Source{State: netpath.SetDenied}},
		{false, data.ResourceServed, Source{}},
		{false, data.ResourcePartial, Source{}},
		{false, data.ResourceUnknown, Source{}},
	} {
		if got := Unsubscribed(c.loading, c.avail); got != c.want {
			t.Fatalf("%v %v: %+v", c.loading, c.avail, got)
		}
	}
}

func TestReadMapsCoverageToSetState(t *testing.T) {
	for name, c := range map[string]struct {
		page    data.ResourcePage
		state   netpath.SetState
		loading bool
	}{
		"completo":          {data.ResourcePage{Coverage: data.Coverage{State: data.CoverageComplete}}, netpath.SetKnown, false},
		"completo truncado": {data.ResourcePage{Coverage: data.Coverage{State: data.CoverageComplete}, Truncated: true}, netpath.SetUnknown, false},
		"leitura pontual":   {data.ResourcePage{Coverage: data.Coverage{State: data.CoverageListOnly}}, netpath.SetKnown, false},
		"pontual truncada":  {data.ResourcePage{Coverage: data.Coverage{State: data.CoverageListOnly}, Truncated: true}, netpath.SetUnknown, false},
		"negado":            {data.ResourcePage{Coverage: data.Coverage{State: data.CoverageDenied}}, netpath.SetDenied, false},
		"coletando":         {data.ResourcePage{Coverage: data.Coverage{State: data.CoverageCollecting}}, netpath.SetUnknown, true},
		"parcial":           {data.ResourcePage{Coverage: data.Coverage{State: data.CoveragePartial}}, netpath.SetUnknown, false},
		"indisponivel":      {data.ResourcePage{Coverage: data.Coverage{State: data.CoverageUnavailable}}, netpath.SetUnknown, false},
		"obsoleto":          {data.ResourcePage{Coverage: data.Coverage{State: data.CoverageStale}}, netpath.SetUnknown, false},
		"sem estado":        {data.ResourcePage{}, netpath.SetUnknown, false},
	} {
		c.page.Items = []data.ResourceRow{row("loja", "a", "1")}
		p := &pager{pages: map[string]data.ResourcePage{"": c.page}}
		set, coverage, loading := Source{Handle: p}.Read(context.Background())
		if set.State != c.state || loading != c.loading || coverage != c.page.Coverage || len(set.Rows) != 1 {
			t.Fatalf("%s: %v %v %+v", name, set.State, loading, coverage)
		}
	}
	for _, s := range []Source{{State: netpath.SetDenied}, {State: netpath.SetAbsent}, {Loading: true}, {}} {
		set, coverage, loading := s.Read(context.Background())
		if set.State != s.State || loading != s.Loading || set.Rows != nil || coverage != (data.Coverage{}) {
			t.Fatalf("sem assinatura: %+v", s)
		}
	}
}

func TestReadPagesUpToTheRowLimit(t *testing.T) {
	p := &pager{pages: map[string]data.ResourcePage{}}
	for i := range 20 {
		cursor, next := "", strconv.Itoa(i+1)
		if i > 0 {
			cursor = strconv.Itoa(i)
		}
		var rows []data.ResourceRow
		for j := range PageLimit {
			rows = append(rows, row("loja", fmt.Sprintf("p-%d-%d", i, j), ""))
		}
		p.pages[cursor] = data.ResourcePage{Items: rows, Continue: next, Coverage: data.Coverage{State: data.CoverageComplete}}
	}
	set, _, _ := Source{Handle: p}.Read(context.Background())
	if len(set.Rows) != RowLimit || set.State != netpath.SetUnknown || len(p.calls) != RowLimit/PageLimit {
		t.Fatalf("%d linhas, estado %v, %d páginas", len(set.Rows), set.State, len(p.calls))
	}
	for _, l := range p.limit {
		if l != PageLimit {
			t.Fatalf("página pedida com %d", l)
		}
	}
	p.pages["2"] = data.ResourcePage{Items: []data.ResourceRow{row("loja", "fim", "")}, Coverage: data.Coverage{State: data.CoverageComplete}}
	p.calls = nil
	set, _, _ = Source{Handle: p}.Read(context.Background())
	if len(set.Rows) != 2*PageLimit+1 || set.State != netpath.SetKnown || !slices.Equal(p.calls, []string{"", "1", "2"}) {
		t.Fatalf("lista completa em três páginas: %d %v %v", len(set.Rows), set.State, p.calls)
	}
}

func TestReadRetriesWhenTheCursorMoves(t *testing.T) {
	p := &pager{pages: map[string]data.ResourcePage{"": {Items: []data.ResourceRow{row("loja", "a", "")}, Continue: "x", Coverage: data.Coverage{State: data.CoverageComplete}}}}
	set, coverage, loading := Source{Handle: p}.Read(context.Background())
	if set.Rows != nil || set.State != netpath.SetUnknown || loading || coverage != (data.Coverage{}) || len(p.calls) != 2*Attempts {
		t.Fatalf("cursor perdido: %+v %d chamadas", set, len(p.calls))
	}
}

func TestReadObservesTheContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p := complete(row("loja", "a", ""))
	if set, _, _ := (Source{Handle: p}).Read(ctx); set.Rows != nil || len(p.calls) != 0 {
		t.Fatalf("leu depois de cancelado: %+v", set)
	}
}

type cancelPager struct {
	pager
	cancel context.CancelFunc
}

func (c *cancelPager) Page(cursor string, limit int) data.ResourcePage {
	c.cancel()
	return c.pager.Page(cursor, limit)
}

func TestReadStopsPagingAfterCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	p := &cancelPager{pager: pager{pages: map[string]data.ResourcePage{"": {Items: []data.ResourceRow{row("loja", "a", "")}, Continue: "1", Coverage: data.Coverage{State: data.CoverageComplete}}}}, cancel: cancel}
	set, _, _ := Source{Handle: p}.Read(ctx)
	if len(p.calls) != 1 || set.State != netpath.SetUnknown {
		t.Fatalf("seguiu paginando depois do cancelamento: %v %v", p.calls, set.State)
	}
}

func labels(kv ...string) data.Labels {
	var out data.Labels
	for i := 0; i < len(kv); i += 2 {
		out = append(out, data.Label{Key: kv[i], Value: kv[i+1]})
	}
	return out
}

func app() (Request, netpath.Graph, netpath.Target) {
	own := row("loja", "web", "dep-1")
	own.Network = &data.NetworkFacts{Template: &data.TemplateFacts{Labels: labels("app", "web")}}
	pod := row("loja", "web-1", "pod-1")
	pod.Network = &data.NetworkFacts{Pod: &data.PodFacts{Labels: labels("app", "web"), Ready: data.TriTrue, Phase: "Running"}}
	svc := row("loja", "web", "svc-1")
	svc.Network = &data.NetworkFacts{Service: &data.ServiceFacts{Type: "ClusterIP", ClusterIPs: []string{"10.0.0.1"}, Selector: labels("app", "web"), Ports: []data.ServicePort{{Port: 80, Protocol: "TCP"}}}}
	sources := map[schema.GroupVersionResource]Source{
		ServiceGVR:       {Handle: complete(svc)},
		EndpointSliceGVR: {Handle: complete()},
		IngressGVR:       {Handle: complete()},
		IngressClassGVR:  {Handle: complete()},
		NetPolicyGVR:     {Handle: complete()},
		PodGVR:           {Handle: complete(pod)},
		NodeGVR:          {Handle: complete()},
		deployGVR:        {Handle: complete(own)},
	}
	known := netpath.Set{State: netpath.SetKnown}
	g := netpath.Graph{Services: netpath.Set{Rows: []data.ResourceRow{svc}, State: netpath.SetKnown}, Slices: known, Ingresses: known, Classes: known, Policies: known, Pods: netpath.Set{Rows: []data.ResourceRow{pod}, State: netpath.SetKnown}, Nodes: known}
	target := netpath.Target{Kind: netpath.TargetWorkload, Namespace: "loja", Name: "web", UID: "dep-1", Labels: labels("app", "web"), LabelsKnown: true}
	return Request{Target: Target{Kind: netpath.TargetWorkload, GVR: deployGVR, Namespace: "loja", Name: "web", UID: "dep-1"}, Sources: sources}, g, target
}

func TestRunMatchesTheAccessReport(t *testing.T) {
	req, g, target := app()
	view, err := req.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want, err := netpath.AccessContext(context.Background(), g, target)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(view.Report, want) || view.Gone || view.Loading || view.Row == nil || view.Row.Ref.UID != "dep-1" {
		t.Fatalf("relatório diferente:\n%+v\n%+v", view, want)
	}
	if len(want.Addresses) == 0 {
		t.Fatal("fixture sem endereço não prova nada")
	}
}

func TestRunUsesTemplateLabelsOnlyWhenWhole(t *testing.T) {
	req, g, target := app()
	own := req.Sources[deployGVR].Handle.(*pager).pages[""].Items[0]
	own.Network = &data.NetworkFacts{Template: own.Network.Template, Truncated: true}
	req.Sources[deployGVR] = Source{Handle: complete(own)}
	view, err := req.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	target.Labels, target.LabelsKnown = nil, false
	want, _ := netpath.AccessContext(context.Background(), g, target)
	if !reflect.DeepEqual(view.Report, want) {
		t.Fatalf("labels truncadas usadas:\n%+v\n%+v", view.Report, want)
	}
}

func TestRunMarksGoneTargets(t *testing.T) {
	for name, c := range map[string]struct {
		own  Source
		gone bool
	}{
		"recriado":            {Source{Handle: complete(row("loja", "web", "dep-2"))}, true},
		"ausente e conhecido": {Source{Handle: complete(row("loja", "outro", "dep-9"))}, true},
		"ausente e parcial":   {Source{Handle: &pager{pages: map[string]data.ResourcePage{"": {Coverage: data.Coverage{State: data.CoveragePartial}}}}}, false},
		"outro namespace":     {Source{Handle: complete(row("outro", "web", "dep-1"))}, true},
		"sem assinatura":      {Source{}, false},
		"negado":              {Source{State: netpath.SetDenied}, false},
	} {
		req, _, _ := app()
		req.Sources[deployGVR] = c.own
		view, err := req.Run(context.Background())
		if err != nil || view.Gone != c.gone || view.Row != nil {
			t.Fatalf("%s: %+v %v", name, view, err)
		}
		if c.gone && !reflect.DeepEqual(view.Report, netpath.Report{}) {
			t.Fatalf("%s: alvo sumido com relatório", name)
		}
	}
	req, _, _ := app()
	req.Target.UID = ""
	req.Sources[deployGVR] = Source{Handle: complete(row("loja", "web", "dep-2"))}
	if view, _ := req.Run(context.Background()); view.Gone || view.Row == nil || view.Row.Ref.UID != "dep-2" {
		t.Fatalf("alvo sem UID não aceita a linha pelo nome: %+v", view)
	}
}

func TestRunOwnSetFollowsTheKind(t *testing.T) {
	for _, c := range []struct {
		kind netpath.TargetKind
		gvr  schema.GroupVersionResource
		name string
		uid  string
	}{
		{netpath.TargetService, ServiceGVR, "web", "svc-1"},
		{netpath.TargetPod, PodGVR, "web-1", "pod-1"},
	} {
		req, _, _ := app()
		delete(req.Sources, deployGVR)
		req.Target = Target{Kind: c.kind, GVR: c.gvr, Namespace: "loja", Name: c.name, UID: c.uid}
		view, err := req.Run(context.Background())
		if err != nil || view.Gone || view.Row == nil || view.Row.Ref.UID != c.uid {
			t.Fatalf("%v: %+v %v", c.kind, view, err)
		}
	}
	req, _, _ := app()
	ing := row("loja", "web", "ing-1")
	req.Sources[IngressGVR] = Source{Handle: complete(ing)}
	req.Target = Target{Kind: netpath.TargetIngress, GVR: IngressGVR, Namespace: "loja", Name: "web", UID: "ing-1"}
	if view, err := req.Run(context.Background()); err != nil || view.Row == nil || view.Row.Ref.UID != "ing-1" {
		t.Fatalf("ingress: %+v %v", view, err)
	}
}

func TestRunNotesListOnlySources(t *testing.T) {
	req, _, _ := app()
	svc := req.Sources[ServiceGVR].Handle.(*pager)
	page := svc.pages[""]
	page.Coverage.State = data.CoverageListOnly
	svc.pages[""] = page
	pods := req.Sources[PodGVR].Handle.(*pager)
	page = pods.pages[""]
	page.Coverage.State = data.CoverageListOnly
	pods.pages[""] = page
	view, err := req.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"services: leitura pontual, sem acompanhamento; r recarrega", "pods: leitura pontual, sem acompanhamento; r recarrega"}
	if len(view.Report.Notes) < 2 || !slices.Equal(view.Report.Notes[len(view.Report.Notes)-2:], want) {
		t.Fatalf("notas: %q", view.Report.Notes)
	}
}

func TestRunPropagatesLoading(t *testing.T) {
	req, _, _ := app()
	req.Sources[NodeGVR] = Source{Loading: true}
	if view, err := req.Run(context.Background()); err != nil || !view.Loading {
		t.Fatalf("carregando perdido: %+v %v", view, err)
	}
	req, _, _ = app()
	req.Sources[EndpointSliceGVR] = Source{Handle: &pager{pages: map[string]data.ResourcePage{"": {Coverage: data.Coverage{State: data.CoverageCollecting}}}}}
	if view, _ := req.Run(context.Background()); !view.Loading {
		t.Fatal("coleta em andamento não marcou carregando")
	}
}

func TestRunMissingSourcesAreUnknown(t *testing.T) {
	req, g, target := app()
	delete(req.Sources, NetPolicyGVR)
	delete(req.Sources, NodeGVR)
	g.Policies, g.Nodes = netpath.Set{}, netpath.Set{}
	view, err := req.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want, _ := netpath.AccessContext(context.Background(), g, target)
	if !reflect.DeepEqual(view.Report, want) {
		t.Fatalf("fonte ausente não ficou desconhecida:\n%+v\n%+v", view.Report, want)
	}
}

func TestRunReturnsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req, _, _ := app()
	view, err := req.Run(ctx)
	if !errors.Is(err, context.Canceled) || !reflect.DeepEqual(view, View{}) {
		t.Fatalf("cancelado: %+v %v", view, err)
	}
	for _, p := range req.Sources {
		if p.Handle.(*pager).calls != nil {
			t.Fatal("leu fonte depois de cancelado")
		}
	}
}

type movingPager struct {
	pager
	lost int
}

func (m *movingPager) Page(cursor string, limit int) data.ResourcePage {
	page := m.pager.Page(cursor, limit)
	if cursor != "" && m.lost > 0 {
		m.lost--
		return data.ResourcePage{}
	}
	return page
}

func TestReadRecoversOnTheLastAttempt(t *testing.T) {
	pages := map[string]data.ResourcePage{
		"":  {Items: []data.ResourceRow{row("loja", "a", "")}, Continue: "1", Coverage: data.Coverage{State: data.CoverageComplete}},
		"1": {Items: []data.ResourceRow{row("loja", "b", "")}, Coverage: data.Coverage{State: data.CoverageComplete}},
	}
	p := &movingPager{pager: pager{pages: pages}, lost: 2}
	set, _, _ := Source{Handle: p}.Read(context.Background())
	if len(set.Rows) != 2 || set.State != netpath.SetKnown || len(p.calls) != 6 {
		t.Fatalf("terceira tentativa não recuperou: %+v %v", set, p.calls)
	}
	p = &movingPager{pager: pager{pages: pages}, lost: 3}
	if set, _, _ = (Source{Handle: p}).Read(context.Background()); set.Rows != nil || len(p.calls) != 6 {
		t.Fatalf("quarta tentativa feita: %v", p.calls)
	}
}

func TestRunStopsReadingWhenCanceledMidway(t *testing.T) {
	req, _, _ := app()
	ctx, cancel := context.WithCancel(context.Background())
	req.Target = Target{Kind: netpath.TargetService, GVR: ServiceGVR, Namespace: "loja", Name: "sumido", UID: "svc-9"}
	req.Sources[ServiceGVR] = Source{Handle: &cancelPager{pager: *complete(row("loja", "web", "svc-1")), cancel: cancel}}
	view, err := req.Run(ctx)
	if !errors.Is(err, context.Canceled) || !reflect.DeepEqual(view, View{}) {
		t.Fatalf("cancelado no meio virou resultado: %+v %v", view, err)
	}
	for gvr, s := range req.Sources {
		if p, ok := s.Handle.(*pager); ok && gvr != ServiceGVR && p.calls != nil {
			t.Fatalf("%s lido depois do cancelamento", gvr.Resource)
		}
	}
}

type countdown struct {
	context.Context
	left int
}

func (c *countdown) Err() error {
	if c.left--; c.left < 0 {
		return context.Canceled
	}
	return nil
}

func TestRunIsAllOrNothingAtEveryCheckpoint(t *testing.T) {
	req, _, _ := app()
	want, err := req.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for n := 0; ; n++ {
		req, _, _ := app()
		view, err := req.Run(&countdown{Context: context.Background(), left: n})
		if err == nil {
			if !reflect.DeepEqual(view, want) {
				t.Fatalf("checkpoint %d: resultado diferente sem erro", n)
			}
			if n < 10 {
				t.Fatalf("só %d checkpoints", n)
			}
			return
		}
		if !errors.Is(err, context.Canceled) || !reflect.DeepEqual(view, View{}) {
			t.Fatalf("checkpoint %d: %+v %v", n, view, err)
		}
		if n > 10000 {
			t.Fatal("cancelamento sem fim")
		}
	}
}

func TestRunMarksRecreatedTargetsEvenWithPartialLists(t *testing.T) {
	req, _, _ := app()
	req.Sources[deployGVR] = Source{Handle: &pager{pages: map[string]data.ResourcePage{"": {Items: []data.ResourceRow{row("loja", "web", "dep-2")}, Coverage: data.Coverage{State: data.CoveragePartial}}}}}
	if view, err := req.Run(context.Background()); err != nil || !view.Gone || view.Row != nil {
		t.Fatalf("recriado com lista parcial: %+v %v", view, err)
	}
}

func TestRunPassesTheExactIdentityToNetpath(t *testing.T) {
	for _, order := range [][]string{{"svc-1", "svc-2"}, {"svc-2", "svc-1"}} {
		req, g, _ := app()
		var rows []data.ResourceRow
		for _, uid := range order {
			svc := req.Sources[ServiceGVR].Handle.(*pager).pages[""].Items[0]
			svc.Ref.UID = uid
			rows = append(rows, svc)
		}
		req.Sources[ServiceGVR] = Source{Handle: complete(rows...)}
		g.Services.Rows = rows
		req.Target = Target{Kind: netpath.TargetService, GVR: ServiceGVR, Namespace: "loja", Name: "web", UID: "svc-1"}
		view, err := req.Run(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		want, _ := netpath.AccessContext(context.Background(), g, netpath.Target{Kind: netpath.TargetService, Namespace: "loja", Name: "web", UID: "svc-1"})
		if !reflect.DeepEqual(view.Report, want) {
			t.Fatalf("%v: identidade perdida:\n%+v\n%+v", order, view.Report, want)
		}
	}
}

func TestRunIgnoresTemplateFactsOutsideWorkloads(t *testing.T) {
	req, g, _ := app()
	pod := req.Sources[PodGVR].Handle.(*pager).pages[""].Items[0]
	pod.Network = &data.NetworkFacts{Pod: pod.Network.Pod, Template: &data.TemplateFacts{Labels: labels("app", "api")}}
	req.Sources[PodGVR] = Source{Handle: complete(pod)}
	g.Pods.Rows = []data.ResourceRow{pod}
	delete(req.Sources, deployGVR)
	req.Target = Target{Kind: netpath.TargetPod, GVR: PodGVR, Namespace: "loja", Name: "web-1", UID: "pod-1"}
	view, err := req.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want, _ := netpath.AccessContext(context.Background(), g, netpath.Target{Kind: netpath.TargetPod, Namespace: "loja", Name: "web-1", UID: "pod-1"})
	if !reflect.DeepEqual(view.Report, want) || len(want.Addresses) == 0 {
		t.Fatalf("template de pod usado como labels:\n%+v\n%+v", view.Report, want)
	}
}
