package app

import (
	"context"

	tea "charm.land/bubbletea/v2"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/vynazevedo/lazykube/internal/data"
	"github.com/vynazevedo/lazykube/internal/netgraph"
	"github.com/vynazevedo/lazykube/internal/netpath"
	"github.com/vynazevedo/lazykube/internal/ui"
)

type accessTarget struct {
	active    bool
	kind      netpath.TargetKind
	gvr       schema.GroupVersionResource
	namespace string
	name      string
	uid       string
}

type accessView struct {
	report  netpath.Report
	row     *data.ResourceRow
	loading bool
	gone    bool
}

type accessState struct {
	target    accessTarget
	subs      map[schema.GroupVersionResource]*resourceSub
	seq       uint64
	computing bool
	dirty     bool
	stop      context.CancelFunc
	view      *accessView
	scroll    int
}

type accessMsg struct {
	session  uint64
	seq      uint64
	canceled bool
	view     accessView
}

func (a accessState) halt() {
	if a.stop != nil {
		a.stop()
	}
}

func (a accessState) closed() accessState {
	a.halt()
	return accessState{seq: a.seq + 1}
}

func (m Model) accessTarget() accessTarget {
	r := m.nav.Active()
	if r.Kind == RoutePod {
		if m.tab != ui.TabDescribe || r.Ref.Name == "" {
			return accessTarget{}
		}
		pod := m.selectedPod()
		if pod == nil {
			return accessTarget{}
		}
		uid := r.Ref.UID
		if uid == "" {
			uid = pod.UID
		}
		return accessTarget{active: true, kind: netpath.TargetPod, gvr: podGVR, namespace: r.Ref.Namespace, name: r.Ref.Name, uid: uid}
	}
	w, ref, ok := m.activeResource()
	if !ok {
		return accessTarget{}
	}
	t := accessTarget{active: true, gvr: w.gvr, namespace: ref.Namespace, name: ref.Name, uid: ref.UID}
	switch w.net {
	case data.NetworkService:
		t.kind = netpath.TargetService
	case data.NetworkIngress:
		t.kind = netpath.TargetIngress
	case "":
		t.kind = netpath.TargetWorkload
	default:
		return accessTarget{}
	}
	return t
}

func (t accessTarget) graph() netgraph.Target {
	return netgraph.Target{Kind: t.kind, GVR: t.gvr, Namespace: t.namespace, Name: t.name, UID: t.uid}
}

func graphLeaves(t accessTarget) []workloadLeaf {
	leaves := netgraph.Leaves(t.graph())
	out := make([]workloadLeaf, 0, len(leaves))
	for _, l := range leaves {
		w := workloadLeaf{gvr: l.GVR, scope: leafScope{fixed: true, cluster: l.Cluster, namespace: l.Namespace}, field: l.Name}
		out = append(out, w)
	}
	return out
}

func (m *Model) followAccess() []workloadLeaf {
	t := m.accessTarget()
	if !t.active {
		if m.acc.target.active || len(m.acc.subs) > 0 {
			for _, s := range m.acc.subs {
				s.release()
			}
			m.acc = m.acc.closed()
			m.urls = urlPicker{}
		}
		return nil
	}
	if t != m.acc.target {
		m.urls = urlPicker{}
		m.acc.halt()
		subs, seq := m.acc.subs, m.acc.seq+1
		m.acc = accessState{target: t, subs: subs, seq: seq, dirty: true}
	}
	return graphLeaves(t)
}

func (m Model) openedAccess(msg resourceSubMsg) (Model, tea.Cmd, bool) {
	s := matchSub(m.acc.subs, msg.tag, m.session.Generation)
	if s == nil {
		return m, nil, false
	}
	next := *s
	next.loading = false
	m.acc.dirty = true
	if msg.err != nil || msg.handle == nil {
		next.err = "assinatura indisponível"
	} else {
		next.handle = msg.handle
	}
	subs := make(map[schema.GroupVersionResource]*resourceSub, len(m.acc.subs))
	for gvr, old := range m.acc.subs {
		subs[gvr] = old
	}
	subs[msg.tag.key.GVR] = &next
	m.acc.subs = subs
	if next.handle == nil {
		return m, nil, true
	}
	return m, waitResource(next.handle, next.done, msg.tag), true
}

func (m *Model) computeAccess() tea.Cmd {
	a := &m.acc
	if !a.target.active || !a.dirty || a.computing || m.res.catalog == nil {
		return nil
	}
	a.dirty, a.computing = false, true
	a.seq++
	req := netgraph.Request{Target: a.target.graph(), Sources: make(map[schema.GroupVersionResource]netgraph.Source, len(a.subs))}
	for gvr, s := range a.subs {
		req.Sources[gvr] = m.graphSource(gvr, s)
	}
	ctx, cancel := context.WithCancel(m.life)
	a.stop = cancel
	session, seq := m.session.Generation, a.seq
	return func() tea.Msg {
		defer cancel()
		view, err := req.Run(ctx)
		return accessMsg{session: session, seq: seq, canceled: err != nil, view: accessView{report: view.Report, row: view.Row, loading: view.Loading, gone: view.Gone}}
	}
}

func (m Model) graphSource(gvr schema.GroupVersionResource, s *resourceSub) netgraph.Source {
	if s.handle != nil {
		return netgraph.Source{Handle: s.handle}
	}
	return netgraph.Unsubscribed(s.loading, m.res.catalog.Lookup(gvr).Availability)
}

func (m *Model) storeAccess(msg accessMsg) {
	if msg.session != m.session.Generation || msg.seq != m.acc.seq || !m.acc.target.active {
		return
	}
	m.acc.computing = false
	m.acc.halt()
	m.acc.stop = nil
	if msg.canceled {
		return
	}
	view := msg.view
	m.acc.view = &view
	if view.gone {
		m.urls = urlPicker{}
	}
	m.clampAccess()
}

func (m Model) accessView() *ui.AccessView {
	if !m.acc.target.active {
		return nil
	}
	out := &ui.AccessView{Loading: true}
	if _, ok := m.browser(); !ok {
		out.Loading, out.Err = false, "esta fonte não oferece o catálogo de recursos"
		return out
	}
	if v := m.acc.view; v != nil {
		out.Loading, out.Report, out.Gone = v.loading, &v.report, v.gone
	}
	return out
}

func (m Model) accessAddresses() []netpath.Address {
	if m.acc.view == nil || !m.acc.target.active {
		return nil
	}
	return m.acc.view.report.Addresses
}

func (m *Model) clampAccess() {
	if m.nav.Active().Kind != RouteResource {
		m.clampScroll()
		return
	}
	m.acc.scroll = max(0, min(m.acc.scroll, len(m.resourceDetailState().Rows())-ui.ResourceDetailRows(m.layout.Table.H)))
}

func (m Model) diagnosis() ui.Diagnosis {
	return ui.Diagnosis{Containers: m.dg.containers, LogContainer: m.dg.logView.Container, Access: m.podAccess()}
}

func (m Model) podAccess() *ui.AccessView {
	if !m.inDetail() {
		return nil
	}
	return m.accessView()
}
