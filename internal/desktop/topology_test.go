package desktop

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/vynazevedo/lazykube/internal/appdiag"
	"github.com/vynazevedo/lazykube/internal/topology"
)

var update = flag.Bool("update", false, "update golden files")

var opaqueID = regexp.MustCompile(`^n[1-9][0-9]{0,2}$`)

func scene(t *testing.T, topo Topology, key string) TopologyScene {
	t.Helper()
	for _, s := range topo.Scenes {
		if s.Key == key {
			return s
		}
	}
	t.Fatalf("scene %q missing", key)
	return TopologyScene{}
}

func nodeNamed(t *testing.T, s TopologyScene, kind, name string) TopologyNode {
	t.Helper()
	for _, n := range s.Nodes {
		if n.Kind == kind && n.Name == name {
			return n
		}
	}
	t.Fatalf("%s %s missing from scene %s", kind, name, s.Key)
	return TopologyNode{}
}

func TestDemoTopologyShowsTheStableAndTheBrokenRollout(t *testing.T) {
	topo := NewDemoFacade("dev", testNow).Topology()
	if topo.Schema != Schema || topo.Mode != ModeDemo || !topo.ReadOnly || len(topo.Scenes) != 2 {
		t.Fatalf("header: %+v", topo)
	}
	stable, broken := scene(t, topo, "estavel"), scene(t, topo, "rollout")
	for _, s := range []TopologyScene{stable, broken} {
		if s.Target != "Deployment loja/checkout" || s.Partial || s.Truncated || len(s.Gaps) != 0 || s.OmittedNodes != 0 || s.OmittedEdges != 0 {
			t.Fatalf("scene %s is the complete demo target: %+v", s.Key, s)
		}
		var labels []string
		for _, c := range s.Columns {
			labels = append(labels, c.Label)
		}
		if strings.Join(labels, ",") != "Entrada,Serviço,Workload,Revisões,Pods" {
			t.Fatalf("scene %s columns: %v", s.Key, labels)
		}
	}
	if stable.State != "ready" || stable.Tone != ToneOK || len(stable.Nodes) != 9 {
		t.Fatalf("stable scene: %s with %d nodes", stable.State, len(stable.Nodes))
	}
	for _, n := range stable.Nodes {
		if n.State != "ready" {
			t.Fatalf("stable scene has %s %s %s", n.Kind, n.Name, n.State)
		}
	}
	if broken.State != "broken" || broken.Tone != ToneBad || len(broken.Nodes) != 11 {
		t.Fatalf("broken scene: %s with %d nodes", broken.State, len(broken.Nodes))
	}
	for kind, name := range map[string]string{"Deployment": "checkout", "ReplicaSet": "checkout-42", "Pod": "checkout-9c2d-x"} {
		if n := nodeNamed(t, broken, kind, name); n.State != "broken" || n.Tone != ToneBad {
			t.Errorf("%s %s should be broken: %+v", kind, name, n)
		}
	}
	for _, name := range []string{"checkout-7f6b-a", "checkout-7f6b-b", "checkout-7f6b-c"} {
		if n := nodeNamed(t, broken, "Pod", name); n.State != "ready" {
			t.Errorf("old pod %s keeps serving: %+v", name, n)
		}
	}
	if n := nodeNamed(t, broken, "Ingress", "loja"); n.Column != int(topology.ColumnEntry) || n.Row != 0 {
		t.Errorf("ingress position: %+v", n)
	}
	nodeNamed(t, broken, "HPA", "checkout")
	nodeNamed(t, broken, "Service", "checkout")
	nodeNamed(t, broken, "EndpointSlice", "checkout-x1")
}

func TestTopologyIDsAreOpaqueAndEdgesStayInside(t *testing.T) {
	topo := NewDemoFacade("dev", testNow).Topology()
	b, err := json.Marshal(topo)
	if err != nil {
		t.Fatal(err)
	}
	out := string(b)
	for _, sentinel := range []string{demoUIDPrefix, "uid:", "\"uid\"", "resourceVersion", "registry.local", "10.0.0.", "10.1.0.", "203.0.113.", "loja-tls", "<", ">", "javascript:"} {
		if strings.Contains(out, sentinel) {
			t.Errorf("the topology DTO carries %q", sentinel)
		}
	}
	for _, s := range topo.Scenes {
		ids := map[string]bool{}
		for _, n := range s.Nodes {
			if !opaqueID.MatchString(n.ID) || ids[n.ID] {
				t.Fatalf("scene %s node id %q is not a unique opaque id", s.Key, n.ID)
			}
			ids[n.ID] = true
		}
		for _, e := range s.Edges {
			if !ids[e.From] || !ids[e.To] {
				t.Fatalf("scene %s edge %+v points outside the scene", s.Key, e)
			}
		}
	}
}

func hostileGraph() topology.Graph {
	g := topology.Graph{
		Target: appdiag.Target{Kind: appdiag.KindDeployment, Namespace: "loja", Name: "x\x1b[31m\u202e<script>"},
		State:  appdiag.State(99),
	}
	for i := range 3 * maxTopoNodes {
		g.Nodes = append(g.Nodes, topology.Node{
			ID:       "\"Pod\"|\"loja\"|\"uid:secret-uid-" + strconv.Itoa(i) + "\"",
			Kind:     topology.Kind("Weird\x07Kind"),
			Name:     strings.Repeat("n\u202e\x1b", 400) + strconv.Itoa(i),
			UID:      "secret-uid-" + strconv.Itoa(i),
			State:    appdiag.State(-1 - i%3),
			Coverage: appdiag.Coverage(77),
			Text:     "<img src=x onerror=alert(1)>\x00\u2028" + strings.Repeat("t", 4096),
			Hidden:   -5,
			Position: topology.Position{Column: topology.Column(i % 9), Row: 1 << 30},
		})
	}
	g.Nodes = append(g.Nodes, g.Nodes[0])
	for i := range 3 * maxTopoEdges {
		g.Edges = append(g.Edges, topology.Edge{From: g.Nodes[i%len(g.Nodes)].ID, To: g.Nodes[(i+1)%len(g.Nodes)].ID, Kind: topology.EdgeControls, State: appdiag.State(42)})
	}
	g.Edges = append(g.Edges, topology.Edge{From: "missing", To: g.Nodes[0].ID, Kind: topology.EdgeRoutes}, topology.Edge{From: g.Nodes[0].ID, To: g.Nodes[0].ID, Kind: topology.EdgeKind("<b>")})
	for i := range 50 {
		g.Gaps = append(g.Gaps, "gap\x1b[2J "+strconv.Itoa(i)+strings.Repeat("g", 500))
	}
	for c := range 9 {
		g.Columns = append(g.Columns, topology.ColumnInfo{Column: topology.Column(c), Label: "ignored", Rows: 1 << 30})
	}
	return g
}

func TestTopologySceneBoundsAndSanitizesAHostileGraph(t *testing.T) {
	s := topologyScene("x", "x\x1b]0;title\x07", hostileGraph())
	if len(s.Nodes) != maxTopoNodes || len(s.Edges) > maxTopoEdges || len(s.Gaps) != maxTopoGaps || len(s.Columns) > maxTopoColumns {
		t.Fatalf("caps: %d nodes, %d edges, %d gaps, %d columns", len(s.Nodes), len(s.Edges), len(s.Gaps), len(s.Columns))
	}
	if !s.Partial || !s.Truncated || s.OmittedNodes == 0 || s.OmittedEdges == 0 {
		t.Fatalf("a cut is never silent: %+v", s)
	}
	if s.State != "unknown" || s.Tone != ToneIdle {
		t.Fatalf("an unknown state is indeterminate, not ready: %s", s.State)
	}
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	out := string(b)
	for _, bad := range []string{"secret-uid", "uid:", "\x1b", "\u202e", "\x07", "\u2028", "\\u0000", "<", ">", "Weird"} {
		if strings.Contains(out, bad) {
			t.Errorf("hostile input leaked %q into the DTO", bad)
		}
	}
	strs := append([]string{s.Label, s.Target}, s.Gaps...)
	for _, n := range s.Nodes {
		if !opaqueID.MatchString(n.ID) || n.Kind != "Objeto" || n.Coverage != "desconhecida" || n.State != "unknown" {
			t.Fatalf("node not normalized: %+v", n)
		}
		if n.Column < 0 || n.Column >= maxTopoColumns || n.Row < 0 || n.Row > maxTopoRow || n.Hidden < 0 {
			t.Fatalf("node position or count out of bounds: %+v", n)
		}
		strs = append(strs, n.Name, n.Text)
	}
	for _, e := range s.Edges {
		if e.Kind != "controla" || e.State != "unknown" {
			t.Fatalf("edge not normalized: %+v", e)
		}
	}
	for _, c := range s.Columns {
		if c.Rows > maxTopoRow+1 || c.Label == "ignored" {
			t.Fatalf("column not derived from the kept nodes: %+v", c)
		}
	}
	for _, v := range strs {
		if utf8.RuneCountInString(v) > maxText || !utf8.ValidString(v) {
			t.Fatalf("string over %d runes or invalid: %q", maxText, v)
		}
	}
}

func TestTopologyCutAloneMarksTheScenePartial(t *testing.T) {
	g := topology.Graph{State: appdiag.StateReady}
	for i := range maxTopoNodes + 1 {
		g.Nodes = append(g.Nodes, topology.Node{ID: "pod-" + strconv.Itoa(i), Kind: topology.KindPod, Name: "p" + strconv.Itoa(i), State: appdiag.StateReady, Coverage: appdiag.CoverageComplete, Position: topology.Position{Column: topology.ColumnPods, Row: i}})
	}
	s := topologyScene("x", "x", g)
	if len(s.Nodes) != maxTopoNodes || s.OmittedNodes != 1 || !s.Partial || !s.Truncated {
		t.Fatalf("one node over the cap: %d kept, %d omitted, partial %v, truncated %v", len(s.Nodes), s.OmittedNodes, s.Partial, s.Truncated)
	}
	g.Nodes = g.Nodes[:2]
	g.Edges = []topology.Edge{{From: "pod-0", To: "pod-1", Kind: topology.EdgeKind("novo")}}
	if s := topologyScene("x", "x", g); s.OmittedEdges != 1 || !s.Partial || !s.Truncated {
		t.Fatalf("an edge of unknown kind is dropped and declared: %+v", s)
	}
	if s := topologyScene("x", "x", topology.Graph{}); s.Gaps == nil || s.Nodes == nil || s.Edges == nil || s.Columns == nil {
		t.Fatal("empty lists stay empty arrays, never null")
	}
}

func TestFailedSceneNeverCarriesTheErrorText(t *testing.T) {
	s := failedScene("rollout", "Rollout quebrado")
	if s.State != "unknown" || !s.Partial || len(s.Nodes) != 0 || len(s.Edges) != 0 {
		t.Fatalf("a failed scene is indeterminate and empty: %+v", s)
	}
	if len(s.Gaps) != 1 || s.Gaps[0] != failedGap {
		t.Fatalf("a failed scene says only the fixed message: %q", s.Gaps)
	}
	if strings.ContainsAny(failedGap, ":%") {
		t.Fatalf("the fixed message has no slot for an error text: %q", failedGap)
	}
}

func TestTopologyCopiesAreIndependent(t *testing.T) {
	f := NewDemoFacade("dev", testNow)
	a := f.Topology()
	a.Scenes[0].Nodes[0].Name = "changed"
	a.Scenes[0].Edges[0].Kind = "changed"
	a.Scenes[0].Columns[0].Label = "changed"
	a.Scenes[1] = TopologyScene{}
	b := f.Topology()
	if b.Scenes[0].Nodes[0].Name == "changed" || b.Scenes[0].Edges[0].Kind == "changed" || b.Scenes[0].Columns[0].Label == "changed" || b.Scenes[1].Key == "" {
		t.Fatal("a caller never mutates the facade state")
	}
}

func TestDemoTopologyGolden(t *testing.T) {
	b, err := json.MarshalIndent(NewDemoFacade("dev", testNow).Topology(), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	b = append(b, '\n')
	path := filepath.Join("testdata", "topology_demo.golden.json")
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n")), b) {
		t.Fatalf("topology DTO differs from %s; run with -update after review\n%s", path, b)
	}
}
