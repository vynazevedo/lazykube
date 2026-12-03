package netgraph

import (
	"context"
	"slices"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/vynazevedo/lazykube/internal/data"
	"github.com/vynazevedo/lazykube/internal/netpath"
)

const (
	PageLimit = 500
	RowLimit  = 5000
	Attempts  = 3
)

var (
	PodGVR           = schema.GroupVersionResource{Version: "v1", Resource: "pods"}
	NodeGVR          = schema.GroupVersionResource{Version: "v1", Resource: "nodes"}
	ServiceGVR       = schema.GroupVersionResource{Version: "v1", Resource: "services"}
	EndpointSliceGVR = schema.GroupVersionResource{Group: "discovery.k8s.io", Version: "v1", Resource: "endpointslices"}
	IngressGVR       = schema.GroupVersionResource{Group: "networking.k8s.io", Version: "v1", Resource: "ingresses"}
	IngressClassGVR  = schema.GroupVersionResource{Group: "networking.k8s.io", Version: "v1", Resource: "ingressclasses"}
	NetPolicyGVR     = schema.GroupVersionResource{Group: "networking.k8s.io", Version: "v1", Resource: "networkpolicies"}
)

type Target struct {
	Kind      netpath.TargetKind
	GVR       schema.GroupVersionResource
	Namespace string
	Name      string
	UID       string
}

type Leaf struct {
	GVR       schema.GroupVersionResource
	Cluster   bool
	Namespace string
	Name      string
}

func Leaves(t Target) []Leaf {
	in := func(gvr schema.GroupVersionResource) Leaf { return Leaf{GVR: gvr, Namespace: t.Namespace} }
	wide := func(gvr schema.GroupVersionResource) Leaf { return Leaf{GVR: gvr, Cluster: true} }
	out := []Leaf{in(ServiceGVR), in(EndpointSliceGVR), in(IngressGVR), in(PodGVR), wide(IngressClassGVR)}
	if t.Kind != netpath.TargetIngress {
		out = append(out, wide(NodeGVR))
	}
	if t.Kind == netpath.TargetPod || t.Kind == netpath.TargetWorkload {
		out = append(out, in(NetPolicyGVR))
	}
	if t.Kind == netpath.TargetWorkload {
		own := in(t.GVR)
		own.Name = t.Name
		out = append(out, own)
	}
	return out
}

type Source struct {
	Handle  data.ResourceSubscription
	State   netpath.SetState
	Loading bool
}

func Unsubscribed(loading bool, availability data.ResourceAvailability) Source {
	if loading {
		return Source{Loading: true}
	}
	switch availability {
	case data.ResourceAbsent:
		return Source{State: netpath.SetAbsent}
	case data.ResourceDenied:
		return Source{State: netpath.SetDenied}
	}
	return Source{}
}

func (s Source) Read(ctx context.Context) (netpath.Set, data.Coverage, bool) {
	if s.Handle == nil {
		return netpath.Set{State: s.State}, data.Coverage{}, s.Loading
	}
	for range Attempts {
		if ctx.Err() != nil {
			return netpath.Set{}, data.Coverage{}, false
		}
		page := s.Handle.Page("", PageLimit)
		coverage, truncated := page.Coverage, page.Truncated
		rows := slices.Clone(page.Items)
		moved := false
		for page.Continue != "" && len(rows) < RowLimit && ctx.Err() == nil {
			page = s.Handle.Page(page.Continue, PageLimit)
			if len(page.Items) == 0 {
				moved = true
				break
			}
			rows = append(rows, page.Items...)
		}
		if moved {
			continue
		}
		set := netpath.Set{Rows: rows}
		switch coverage.State {
		case data.CoverageComplete, data.CoverageListOnly:
			if !truncated && page.Continue == "" {
				set.State = netpath.SetKnown
			}
		case data.CoverageDenied:
			set.State = netpath.SetDenied
		}
		return set, coverage, coverage.State == data.CoverageCollecting
	}
	return netpath.Set{}, data.Coverage{}, false
}

type Request struct {
	Target  Target
	Sources map[schema.GroupVersionResource]Source
}

type View struct {
	Report  netpath.Report
	Row     *data.ResourceRow
	Loading bool
	Gone    bool
}

func (r Request) Run(ctx context.Context) (View, error) {
	var view View
	var listOnly []string
	set := func(gvr schema.GroupVersionResource) netpath.Set {
		src, ok := r.Sources[gvr]
		if !ok || ctx.Err() != nil {
			return netpath.Set{}
		}
		out, coverage, loading := src.Read(ctx)
		view.Loading = view.Loading || loading
		if coverage.State == data.CoverageListOnly {
			listOnly = append(listOnly, gvr.Resource)
		}
		return out
	}
	t := r.Target
	target := netpath.Target{Kind: t.Kind, Namespace: t.Namespace, Name: t.Name, UID: t.UID}
	g := netpath.Graph{Services: set(ServiceGVR), Slices: set(EndpointSliceGVR), Ingresses: set(IngressGVR), Classes: set(IngressClassGVR), Policies: set(NetPolicyGVR), Pods: set(PodGVR), Nodes: set(NodeGVR)}
	var own netpath.Set
	switch t.Kind {
	case netpath.TargetWorkload:
		own = set(t.GVR)
	case netpath.TargetService:
		own = g.Services
	case netpath.TargetIngress:
		own = g.Ingresses
	default:
		own = g.Pods
	}
	replaced := false
	if err := ctx.Err(); err != nil {
		return View{}, err
	}
	for _, row := range own.Rows {
		if row.Ref.Namespace != t.Namespace || row.Ref.Name != t.Name {
			continue
		}
		if t.UID == "" || row.Ref.UID == t.UID {
			view.Row = &row
		} else {
			replaced = true
		}
	}
	view.Gone = view.Row == nil && (replaced || own.State == netpath.SetKnown)
	if t.Kind == netpath.TargetWorkload && view.Row != nil && view.Row.Network != nil && view.Row.Network.Template != nil && !view.Row.Network.Truncated {
		target.Labels, target.LabelsKnown = view.Row.Network.Template.Labels, true
	}
	if view.Gone {
		return view, nil
	}
	report, err := netpath.AccessContext(ctx, g, target)
	if err != nil {
		return View{}, err
	}
	view.Report = report
	for _, name := range listOnly {
		view.Report.Notes = append(view.Report.Notes, name+": leitura pontual, sem acompanhamento; r recarrega")
	}
	return view, nil
}
