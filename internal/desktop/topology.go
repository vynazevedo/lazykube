package desktop

import (
	"context"
	"slices"
	"strconv"
	"time"

	"github.com/vynazevedo/lazykube/internal/appdiag"
	"github.com/vynazevedo/lazykube/internal/topology"
)

const (
	maxTopoScenes  = 2
	maxTopoNodes   = topology.MaxNodes
	maxTopoEdges   = topology.MaxEdges
	maxTopoGaps    = 8
	maxTopoColumns = 7
	maxTopoRow     = maxTopoNodes
	topoBuildLimit = 2 * time.Second
)

type TopologyColumn struct {
	Index int    `json:"index"`
	Label string `json:"label"`
	Rows  int    `json:"rows"`
}

type TopologyNode struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	Name       string `json:"name"`
	State      string `json:"state"`
	StateLabel string `json:"stateLabel"`
	Tone       Tone   `json:"tone"`
	Coverage   string `json:"coverage"`
	Text       string `json:"text"`
	Column     int    `json:"column"`
	Row        int    `json:"row"`
	Conflict   bool   `json:"conflict"`
	Hidden     int    `json:"hidden"`
}

type TopologyEdge struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Kind     string `json:"kind"`
	State    string `json:"state"`
	Tone     Tone   `json:"tone"`
	Conflict bool   `json:"conflict"`
}

type TopologyScene struct {
	Key          string           `json:"key"`
	Label        string           `json:"label"`
	Target       string           `json:"target"`
	State        string           `json:"state"`
	StateLabel   string           `json:"stateLabel"`
	Tone         Tone             `json:"tone"`
	Partial      bool             `json:"partial"`
	Truncated    bool             `json:"truncated"`
	Gaps         []string         `json:"gaps"`
	Columns      []TopologyColumn `json:"columns"`
	Nodes        []TopologyNode   `json:"nodes"`
	Edges        []TopologyEdge   `json:"edges"`
	OmittedNodes int              `json:"omittedNodes"`
	OmittedEdges int              `json:"omittedEdges"`
}

type Topology struct {
	Schema   int             `json:"schema"`
	Mode     string          `json:"mode"`
	ReadOnly bool            `json:"readOnly"`
	Scenes   []TopologyScene `json:"scenes"`
}

func (t Topology) clone() Topology {
	t.Scenes = slices.Clone(t.Scenes)
	for i := range t.Scenes {
		s := &t.Scenes[i]
		s.Gaps = slices.Clone(s.Gaps)
		s.Columns = slices.Clone(s.Columns)
		s.Nodes = slices.Clone(s.Nodes)
		s.Edges = slices.Clone(s.Edges)
	}
	return t
}

var stateKeys = map[appdiag.State]struct {
	key, label string
	tone       Tone
}{
	appdiag.StateNotApplicable: {"na", "não aplicável", ToneIdle},
	appdiag.StateReady:         {"ready", "pronto", ToneOK},
	appdiag.StateUnknown:       {"unknown", "indeterminado", ToneIdle},
	appdiag.StateAttention:     {"attention", "atenção", ToneWarn},
	appdiag.StateDraining:      {"draining", "drenando", ToneWarn},
	appdiag.StateBroken:        {"broken", "quebrado", ToneBad},
}

func stateOf(s appdiag.State) (string, string, Tone) {
	if v, ok := stateKeys[s]; ok {
		return v.key, v.label, v.tone
	}
	v := stateKeys[appdiag.StateUnknown]
	return v.key, v.label, v.tone
}

var coverageLabels = map[appdiag.Coverage]string{
	appdiag.CoverageUnknown:    "desconhecida",
	appdiag.CoverageComplete:   "completa",
	appdiag.CoveragePartial:    "parcial",
	appdiag.CoverageCollecting: "coletando",
	appdiag.CoverageStale:      "desatualizada",
	appdiag.CoverageNotServed:  "não servida",
	appdiag.CoverageDenied:     "negada",
}

func coverageOf(c appdiag.Coverage) string {
	if l, ok := coverageLabels[c]; ok {
		return l
	}
	return coverageLabels[appdiag.CoverageUnknown]
}

var kindLabels = map[topology.Kind]string{
	topology.KindIngress:       "Ingress",
	topology.KindService:       "Service",
	topology.KindEndpointSlice: "EndpointSlice",
	topology.KindDeployment:    "Deployment",
	topology.KindStatefulSet:   "StatefulSet",
	topology.KindDaemonSet:     "DaemonSet",
	topology.KindReplicaSet:    "ReplicaSet",
	topology.KindPod:           "Pod",
	topology.KindNode:          "Node",
	topology.KindHPA:           "HPA",
	topology.KindPDB:           "PDB",
	topology.KindConfigMap:     "ConfigMap",
	topology.KindPVC:           "PVC",
	topology.KindSecret:        "Secret",
	topology.KindMixed:         "Objetos",
}

func kindOf(k topology.Kind) string {
	if l, ok := kindLabels[k]; ok {
		return l
	}
	return "Objeto"
}

var edgeLabels = map[topology.EdgeKind]string{
	topology.EdgeRoutes:    "roteia",
	topology.EdgeSelects:   "seleciona",
	topology.EdgeControls:  "controla",
	topology.EdgeSchedules: "agenda em",
	topology.EdgeMounts:    "monta",
	topology.EdgeScales:    "escala",
}

func clamp(v, lo, hi int) int {
	return max(lo, min(v, hi))
}

func columnLabel(c topology.Column) string {
	if c < 0 || int(c) >= maxTopoColumns {
		return ""
	}
	return clean(c.String())
}

func topologyScene(key, label string, g topology.Graph) TopologyScene {
	state, stateLabel, tone := stateOf(g.State)
	s := TopologyScene{
		Key:        key,
		Label:      clean(label),
		Target:     clean(string(g.Target.Kind) + " " + g.Target.Namespace + "/" + g.Target.Name),
		State:      state,
		StateLabel: stateLabel,
		Tone:       tone,
		Partial:    g.Partial,
		Truncated:  g.Truncated,
		Gaps:       []string{},
		Columns:    []TopologyColumn{},
		Nodes:      []TopologyNode{},
		Edges:      []TopologyEdge{},
	}
	for _, gap := range g.Gaps {
		if len(s.Gaps) == maxTopoGaps {
			s.Partial = true
			s.Truncated = true
			break
		}
		s.Gaps = append(s.Gaps, clean(gap))
	}
	used := map[int]bool{}
	ids := make(map[string]string, min(len(g.Nodes), maxTopoNodes))
	for _, n := range g.Nodes {
		if len(s.Nodes) == maxTopoNodes {
			s.OmittedNodes++
			continue
		}
		label := columnLabel(n.Position.Column)
		if label == "" {
			s.OmittedNodes++
			continue
		}
		if _, dup := ids[n.ID]; dup {
			s.OmittedNodes++
			continue
		}
		id := "n" + strconv.Itoa(len(s.Nodes)+1)
		ids[n.ID] = id
		nstate, nlabel, ntone := stateOf(n.State)
		col := int(n.Position.Column)
		used[col] = true
		s.Nodes = append(s.Nodes, TopologyNode{
			ID:         id,
			Kind:       kindOf(n.Kind),
			Name:       clean(n.Name),
			State:      nstate,
			StateLabel: nlabel,
			Tone:       ntone,
			Coverage:   coverageOf(n.Coverage),
			Text:       clean(n.Text),
			Column:     col,
			Row:        clamp(n.Position.Row, 0, maxTopoRow),
			Conflict:   n.Conflict(),
			Hidden:     clamp(n.Hidden, 0, 1<<20),
		})
	}
	for _, e := range g.Edges {
		from, okFrom := ids[e.From]
		to, okTo := ids[e.To]
		kind, okKind := edgeLabels[e.Kind]
		if !okFrom || !okTo || !okKind || len(s.Edges) == maxTopoEdges {
			s.OmittedEdges++
			continue
		}
		estate, _, etone := stateOf(e.State)
		s.Edges = append(s.Edges, TopologyEdge{From: from, To: to, Kind: kind, State: estate, Tone: etone, Conflict: e.Conflict})
	}
	for _, c := range g.Columns {
		idx := int(c.Column)
		if !used[idx] || len(s.Columns) == maxTopoColumns {
			continue
		}
		rows := 0
		for _, n := range s.Nodes {
			if n.Column == idx {
				rows = max(rows, n.Row+1)
			}
		}
		s.Columns = append(s.Columns, TopologyColumn{Index: idx, Label: columnLabel(c.Column), Rows: rows})
	}
	if s.OmittedNodes > 0 || s.OmittedEdges > 0 {
		s.Partial = true
		s.Truncated = true
	}
	return s
}

func failedScene(key, label string, err error) TopologyScene {
	state, stateLabel, tone := stateOf(appdiag.StateUnknown)
	return TopologyScene{
		Key: key, Label: clean(label), State: state, StateLabel: stateLabel, Tone: tone, Partial: true,
		Gaps: []string{clean("topologia não calculada: " + err.Error())}, Columns: []TopologyColumn{}, Nodes: []TopologyNode{}, Edges: []TopologyEdge{},
	}
}

func demoTopology(now time.Time) Topology {
	t := Topology{Schema: Schema, Mode: ModeDemo, ReadOnly: true}
	for _, sc := range []struct {
		key, label string
		in         topology.Input
	}{
		{"estavel", "Estável", demoStableInput(now)},
		{"rollout", "Rollout quebrado", demoBrokenInput(now)},
	} {
		if len(t.Scenes) == maxTopoScenes {
			break
		}
		ctx, cancel := context.WithTimeout(context.Background(), topoBuildLimit)
		g, err := topology.Build(ctx, sc.in, now)
		cancel()
		if err != nil {
			t.Scenes = append(t.Scenes, failedScene(sc.key, sc.label, err))
			continue
		}
		t.Scenes = append(t.Scenes, topologyScene(sc.key, sc.label, g))
	}
	return t
}
