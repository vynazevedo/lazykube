package topology

import (
	"github.com/vynazevedo/lazykube/internal/appdiag"
	"github.com/vynazevedo/lazykube/internal/data"
	"github.com/vynazevedo/lazykube/internal/netpath"
)

const (
	MaxNodes      = 200
	MaxEdges      = 400
	MaxGaps       = 32
	maxReferences = 64
)

type Kind string

const (
	KindIngress       Kind = "Ingress"
	KindService       Kind = "Service"
	KindEndpointSlice Kind = "EndpointSlice"
	KindDeployment    Kind = "Deployment"
	KindStatefulSet   Kind = "StatefulSet"
	KindDaemonSet     Kind = "DaemonSet"
	KindReplicaSet    Kind = "ReplicaSet"
	KindPod           Kind = "Pod"
	KindNode          Kind = "Node"
	KindHPA           Kind = "HorizontalPodAutoscaler"
	KindPDB           Kind = "PodDisruptionBudget"
	KindConfigMap     Kind = "ConfigMap"
	KindPVC           Kind = "PersistentVolumeClaim"
	KindSecret        Kind = "Secret"
	KindMixed         Kind = "Objetos"
)

var kindOrder = []Kind{KindIngress, KindService, KindDeployment, KindStatefulSet, KindDaemonSet, KindHPA, KindPDB, KindEndpointSlice, KindReplicaSet, KindPod, KindNode, KindConfigMap, KindSecret, KindPVC, KindMixed}

func kindRank(k Kind) int {
	for i, o := range kindOrder {
		if o == k {
			return i
		}
	}
	return len(kindOrder)
}

type EdgeKind string

const (
	EdgeRoutes    EdgeKind = "roteia"
	EdgeSelects   EdgeKind = "seleciona"
	EdgeControls  EdgeKind = "controla"
	EdgeSchedules EdgeKind = "agenda em"
	EdgeMounts    EdgeKind = "monta"
	EdgeScales    EdgeKind = "escala"
)

type Column int

const (
	ColumnEntry Column = iota
	ColumnService
	ColumnWorkload
	ColumnRevisions
	ColumnPods
	ColumnNodes
	ColumnConfig
)

func (c Column) String() string {
	return [...]string{"Entrada", "Serviço", "Workload", "Revisões", "Pods", "Nodes", "Configuração"}[c]
}

func columnOf(k Kind) Column {
	switch k {
	case KindIngress:
		return ColumnEntry
	case KindService, KindEndpointSlice:
		return ColumnService
	case KindReplicaSet:
		return ColumnRevisions
	case KindPod:
		return ColumnPods
	case KindNode:
		return ColumnNodes
	case KindConfigMap, KindSecret, KindPVC, KindMixed:
		return ColumnConfig
	}
	return ColumnWorkload
}

type Position struct {
	Column Column
	Row    int
}

type Node struct {
	ID              string
	Kind            Kind
	Namespace       string
	Name            string
	UID             string
	ResourceVersion string
	Generation      appdiag.Count
	State           appdiag.State
	Coverage        appdiag.Coverage
	Text            string
	Links           []appdiag.LinkID
	Copies          int
	Conflicts       int
	Hidden          int
	Position        Position
}

func (n Node) Conflict() bool { return n.Copies > 1 || n.Conflicts > 0 }

func (n Node) Group() bool { return n.Hidden > 0 }

type Edge struct {
	From     string
	To       string
	Kind     EdgeKind
	State    appdiag.State
	Source   string
	Conflict bool
}

type ColumnInfo struct {
	Column Column
	Label  string
	Rows   int
}

type SourceCoverage struct {
	Kind     Kind
	Coverage appdiag.Coverage
	Count    int
}

func (s SourceCoverage) Empty() bool {
	return s.Coverage == appdiag.CoverageComplete && s.Count == 0
}

type Graph struct {
	Target    appdiag.Target
	Nodes     []Node
	Edges     []Edge
	Columns   []ColumnInfo
	Sources   []SourceCoverage
	State     appdiag.State
	Reason    string
	Partial   bool
	Truncated bool
	Gaps      []string
}

func (g Graph) Node(id string) (Node, bool) {
	for _, n := range g.Nodes {
		if n.ID == id {
			return n, true
		}
	}
	return Node{}, false
}

type Object struct {
	Namespace       string
	Name            string
	UID             string
	ResourceVersion string
}

type Claim struct {
	Object
	Phase string
}

type PodSpec struct {
	Namespace  string
	Name       string
	UID        string
	Node       string
	ConfigMaps []string
	Secrets    []string
	Claims     []string
}

type Input struct {
	App          appdiag.Input
	Labels       data.Labels
	LabelsKnown  bool
	Network      netpath.Graph
	Specs        []PodSpec
	SpecSource   appdiag.Source
	ConfigMaps   []Object
	ConfigSource appdiag.Source
	Secrets      []Object
	SecretSource appdiag.Source
	Claims       []Claim
	ClaimSource  appdiag.Source
	MaxNodes     int
}
