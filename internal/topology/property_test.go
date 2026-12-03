package topology

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/vynazevedo/lazykube/internal/appdiag"
	"github.com/vynazevedo/lazykube/internal/data"
	"github.com/vynazevedo/lazykube/internal/netpath"
)

type edit struct {
	name  string
	apply func(*rand.Rand, *Input)
}

func pick[T any](r *rand.Rand, xs []T) T { return xs[r.IntN(len(xs))] }

var coverages = []appdiag.Coverage{appdiag.CoverageComplete, appdiag.CoveragePartial, appdiag.CoverageCollecting, appdiag.CoverageStale, appdiag.CoverageUnknown, appdiag.CoverageNotServed, appdiag.CoverageDenied}

var setStates = []netpath.SetState{netpath.SetKnown, netpath.SetUnknown, netpath.SetDenied, netpath.SetAbsent}

var edits = []edit{
	{"pod alheio", func(r *rand.Rand, in *Input) {
		p := pod(pick(r, []string{"checkout-a", "checkout-a2", "checkout-zz"}), fmt.Sprintf("pod-f%d", r.IntN(4)), pick(r, []string{"rs-other", "", "dep-2"}), pick(r, []string{"True", "False"}))
		if r.IntN(2) == 0 {
			p.Namespace, p.OwnerUID = "outro", "rs-41"
		}
		in.App.Pods = append(in.App.Pods, p)
	}},
	{"pod novo", func(r *rand.Rand, in *Input) {
		uid := fmt.Sprintf("pod-n%d", r.IntN(6))
		p := pod("checkout-"+uid, uid, pick(r, []string{"rs-41", "rs-42", "dep-1"}), pick(r, []string{"True", "False", ""}))
		p.Phase = pick(r, []string{"Running", "Pending", "Succeeded", "Failed"})
		in.App.Pods = append(in.App.Pods, p)
		in.Network.Pods.Rows = append(in.Network.Pods.Rows, podRow(p.Name, uid, pick(r, []data.Tri{data.TriTrue, data.TriFalse, data.TriUnknown})))
		in.Specs = append(in.Specs, spec(p.Name, uid, pick(r, []string{"node-1", "node-2", "node-9", ""})))
	}},
	{"copia de pod", func(r *rand.Rand, in *Input) {
		c := pick(r, in.App.Pods)
		switch r.IntN(4) {
		case 0:
			c.ResourceVersion = "99"
		case 1:
			c.Ready = pick(r, []string{"True", "False", ""})
		case 2:
			c.OwnerUID = pick(r, []string{"rs-other", "rs-41", "rs-42"})
		}
		in.App.Pods = append(in.App.Pods, c)
	}},
	{"copia de rede de pod", func(r *rand.Rand, in *Input) {
		var rows []data.ResourceRow
		for _, row := range in.Network.Pods.Rows {
			if row.Network != nil && row.Network.Pod != nil {
				rows = append(rows, row)
			}
		}
		if len(rows) == 0 {
			return
		}
		c := pick(r, rows)
		facts := *c.Network.Pod
		c.Network = &data.NetworkFacts{Pod: &facts}
		switch r.IntN(4) {
		case 0:
			c.Ref.ResourceVersion = "77"
		case 1:
			facts.Labels = data.Labels{{Key: "app", Value: pick(r, []string{"outro", "checkout"})}}
		case 2:
			facts.Ready = pick(r, []data.Tri{data.TriTrue, data.TriFalse, data.TriUnknown})
		default:
			facts.Terminating = !facts.Terminating
		}
		in.Network.Pods.Rows = append(in.Network.Pods.Rows, c)
	}},
	{"copia de replicaset", func(r *rand.Rand, in *Input) {
		c := pick(r, in.App.ReplicaSets)
		if r.IntN(2) == 0 {
			c.Ready = appdiag.N(int64(r.IntN(4)) - 1)
		}
		if r.IntN(3) == 0 {
			c.OwnerUID = "dep-2"
		}
		in.App.ReplicaSets = append(in.App.ReplicaSets, c)
	}},
	{"copia de service", func(r *rand.Rand, in *Input) {
		c := serviceRow("checkout", "svc-1", appLabel)
		if r.IntN(2) == 0 {
			c.Ref.ResourceVersion = "2"
		}
		if r.IntN(3) == 0 {
			c.Network.Service.Selector = data.Labels{{Key: "app", Value: "outro"}}
		}
		in.Network.Services.Rows = append(in.Network.Services.Rows, c)
	}},
	{"copia de slice", func(r *rand.Rand, in *Input) {
		in.Network.Slices.Rows = append(in.Network.Slices.Rows, sliceRow("checkout-x1", "es-1", pick(r, []string{"checkout", "outro"}), r.IntN(4)))
	}},
	{"copia de ingress", func(r *rand.Rand, in *Input) {
		in.Network.Ingresses.Rows = append(in.Network.Ingresses.Rows, ingressRow("loja", "ing-1", pick(r, []string{"checkout", "outro"})))
	}},
	{"copia de node", func(r *rand.Rand, in *Input) {
		in.Network.Nodes.Rows = append(in.Network.Nodes.Rows, nodeRow(pick(r, []string{"node-1", "node-2"}), pick(r, []string{"n-1", "n-2", "n-x"}), pick(r, []data.Tri{data.TriTrue, data.TriFalse, data.TriUnknown})))
	}},
	{"copia de configmap", func(r *rand.Rand, in *Input) {
		in.ConfigMaps = append(in.ConfigMaps, Object{Namespace: pick(r, []string{"loja", "outro"}), Name: "checkout-config", UID: pick(r, []string{"cm-1", "cm-2"}), ResourceVersion: "3"})
	}},
	{"copia de hpa", func(r *rand.Rand, in *Input) {
		c := in.App.HPAs[0]
		c.Current = appdiag.N(int64(r.IntN(5)))
		if r.IntN(3) == 0 {
			c.TargetName = "outro"
		}
		in.App.HPAs = append(in.App.HPAs, c)
	}},
	{"copia de pdb", func(r *rand.Rand, in *Input) {
		c := in.App.PDBs[0]
		c.DisruptionsAllowed = appdiag.N(int64(r.IntN(3)))
		if r.IntN(3) == 0 {
			c.Selector = &appdiag.Selector{Expressions: []appdiag.Requirement{{Key: "app", Operator: pick(r, []string{"In", "Gt"}), Values: []string{"checkout"}}}}
		}
		in.App.PDBs = append(in.App.PDBs, c)
	}},
	{"copia de spec", func(r *rand.Rand, in *Input) {
		c := pick(r, in.Specs)
		c.Node = pick(r, []string{"node-1", "node-2", "node-9"})
		c.Namespace = pick(r, []string{"loja", "loja", "outro"})
		in.Specs = append(in.Specs, c)
	}},
	{"copia identica", func(r *rand.Rand, in *Input) {
		in.App.Pods = append(in.App.Pods, pick(r, in.App.Pods))
		in.Network.Services.Rows = append(in.Network.Services.Rows, pick(r, in.Network.Services.Rows))
		in.Specs = append(in.Specs, pick(r, in.Specs))
	}},
	{"cobertura", func(r *rand.Rand, in *Input) {
		for _, s := range []*appdiag.Source{&in.App.PodSource, &in.App.ReplicaSetSource, &in.App.HPASource, &in.App.PDBSource, &in.ConfigSource, &in.SecretSource, &in.ClaimSource, &in.App.ControllerSource, &in.SpecSource} {
			if r.IntN(4) == 0 {
				s.Coverage = pick(r, coverages)
			}
		}
		for _, s := range []*netpath.Set{&in.Network.Services, &in.Network.Slices, &in.Network.Ingresses, &in.Network.Nodes, &in.Network.Pods} {
			if r.IntN(5) == 0 {
				s.State, s.Current = pick(r, setStates), r.IntN(2) == 0
			}
		}
	}},
	{"remove referencia", func(r *rand.Rand, in *Input) {
		switch r.IntN(3) {
		case 0:
			in.ConfigMaps = nil
		case 1:
			in.Network.Nodes.Rows = in.Network.Nodes.Rows[:1]
		default:
			in.Claims = nil
		}
	}},
	{"drenando", func(r *rand.Rand, in *Input) {
		row := pick(r, in.Network.Pods.Rows)
		facts := *row.Network.Pod
		facts.Terminating = true
		row.Network = &data.NetworkFacts{Pod: &facts}
		in.Network.Pods.Rows = append(in.Network.Pods.Rows, row)
	}},
	{"limite", func(r *rand.Rand, in *Input) { in.MaxNodes = pick(r, []int{1, 4, 9, 16, 0}) }},
	{"alvo sem identidade", func(r *rand.Rand, in *Input) {
		c := *in.App.Controller
		switch r.IntN(3) {
		case 0:
			in.App.Target.UID = ""
		case 1:
			c.Name, c.UID = "outro", "dep-outro"
			in.App.Pods[0].OwnerUID = "dep-outro"
		default:
			c.UID = "dep-trocado"
		}
		in.App.Controller = &c
	}},
	{"alvo hostil", func(r *rand.Rand, in *Input) {
		switch r.IntN(3) {
		case 0:
			in.App.Target.UID = "dep\n1"
		case 1:
			in.App.Target.Kind = appdiag.KindJob
		default:
			c := *in.App.Controller
			c.UID = "dep\n1"
			in.App.Controller = &c
		}
	}},
	{"referencias em excesso", func(r *rand.Rand, in *Input) {
		s := &in.Specs[r.IntN(len(in.Specs))]
		for i := range pick(r, []int{maxReferences, maxRefsPerKind - 1, maxRefsPerKind + 1}) + r.IntN(3) {
			s.Secrets = append(s.Secrets, fmt.Sprintf("s-%03d", i))
		}
	}},
	{"identidade hostil", func(r *rand.Rand, in *Input) {
		bad := pick(r, []string{"x\ny", "a/b", "c\u202ed", strings.Repeat("u", maxUID+1)})
		switch r.IntN(3) {
		case 0:
			p := pod("hostil", bad, "rs-41", "True")
			in.App.Pods = append(in.App.Pods, p)
		case 1:
			in.Network.Services.Rows = append(in.Network.Services.Rows, serviceRow(bad, "svc-hostil", appLabel))
		default:
			in.Secrets = append(in.Secrets, Object{Namespace: "loja", Name: bad, UID: "sec-hostil"})
		}
	}},
}

func shuffled(r *rand.Rand, in Input) Input {
	mix := func(n int, swap func(i, j int)) { r.Shuffle(n, swap) }
	in.App.Pods = slices.Clone(in.App.Pods)
	mix(len(in.App.Pods), func(i, j int) { in.App.Pods[i], in.App.Pods[j] = in.App.Pods[j], in.App.Pods[i] })
	in.App.ReplicaSets = slices.Clone(in.App.ReplicaSets)
	mix(len(in.App.ReplicaSets), func(i, j int) {
		in.App.ReplicaSets[i], in.App.ReplicaSets[j] = in.App.ReplicaSets[j], in.App.ReplicaSets[i]
	})
	in.App.HPAs = slices.Clone(in.App.HPAs)
	mix(len(in.App.HPAs), func(i, j int) { in.App.HPAs[i], in.App.HPAs[j] = in.App.HPAs[j], in.App.HPAs[i] })
	in.App.PDBs = slices.Clone(in.App.PDBs)
	mix(len(in.App.PDBs), func(i, j int) { in.App.PDBs[i], in.App.PDBs[j] = in.App.PDBs[j], in.App.PDBs[i] })
	in.Specs = slices.Clone(in.Specs)
	mix(len(in.Specs), func(i, j int) { in.Specs[i], in.Specs[j] = in.Specs[j], in.Specs[i] })
	for k := range in.Specs {
		for _, refs := range []*[]string{&in.Specs[k].ConfigMaps, &in.Specs[k].Secrets, &in.Specs[k].Claims} {
			*refs = slices.Clone(*refs)
			mix(len(*refs), func(i, j int) { (*refs)[i], (*refs)[j] = (*refs)[j], (*refs)[i] })
		}
	}
	in.Secrets = slices.Clone(in.Secrets)
	mix(len(in.Secrets), func(i, j int) { in.Secrets[i], in.Secrets[j] = in.Secrets[j], in.Secrets[i] })
	in.Claims = slices.Clone(in.Claims)
	mix(len(in.Claims), func(i, j int) { in.Claims[i], in.Claims[j] = in.Claims[j], in.Claims[i] })
	in.ConfigMaps = slices.Clone(in.ConfigMaps)
	mix(len(in.ConfigMaps), func(i, j int) { in.ConfigMaps[i], in.ConfigMaps[j] = in.ConfigMaps[j], in.ConfigMaps[i] })
	for _, s := range []*netpath.Set{&in.Network.Services, &in.Network.Slices, &in.Network.Ingresses, &in.Network.Nodes, &in.Network.Pods} {
		s.Rows = slices.Clone(s.Rows)
		mix(len(s.Rows), func(i, j int) { s.Rows[i], s.Rows[j] = s.Rows[j], s.Rows[i] })
	}
	return in
}

func allowedPods(in Input) map[string]bool {
	t, c := in.App.Target, in.App.Controller
	if t.UID == "" || c == nil || c.UID != t.UID || c.Name != t.Name || c.Kind != t.Kind || c.Namespace != t.Namespace {
		return map[string]bool{}
	}
	owners := map[string]bool{"dep-1": true}
	for _, rs := range in.App.ReplicaSets {
		if rs.OwnerUID == "dep-1" && rs.Namespace == "loja" {
			owners[rs.UID] = true
		}
	}
	out := map[string]bool{}
	for _, p := range in.App.Pods {
		if p.Namespace == "loja" && owners[p.OwnerUID] {
			out[p.UID] = true
		}
	}
	return out
}

func checkReason(t *testing.T, g Graph) {
	t.Helper()
	if g.Partial && g.State == appdiag.StateReady {
		t.Fatalf("grafo parcial pronto: %q", g.Reason)
	}
	if (g.Reason != "") != (g.Partial && g.State == appdiag.StateUnknown) {
		t.Fatalf("motivo incoerente: %v %q parcial=%v", g.State, g.Reason, g.Partial)
	}
}

func TestInvalidTargetsKeepTheReasonContract(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 2026))
	edits := []func(*appdiag.Target){
		func(x *appdiag.Target) { x.Kind = "Bucket" },
		func(x *appdiag.Target) { x.Kind = "" },
		func(x *appdiag.Target) { x.Name = "" },
		func(x *appdiag.Target) { x.Name = strings.Repeat("a", 300) },
		func(x *appdiag.Target) { x.Namespace = "" },
		func(x *appdiag.Target) { x.Namespace = "Loja\n" },
		func(x *appdiag.Target) { x.Name = "web\u202e" },
		func(x *appdiag.Target) { x.UID = strings.Repeat("u", 300) },
	}
	seen := 0
	for range 300 {
		in := pick(r, []func() Input{healthy, func() Input { return rollout(healthy()) }})()
		for range 1 + r.IntN(3) {
			pick(r, edits)(&in.App.Target)
		}
		g := build(t, in)
		checkReason(t, g)
		if slices.Contains(g.Gaps, "alvo fora do contrato de identidade") {
			seen++
			if g.Reason != "alvo fora do contrato de identidade" || g.State != appdiag.StateUnknown || !g.Partial {
				t.Fatalf("alvo inválido: %v %q %v", g.State, g.Reason, g.Gaps)
			}
		}
	}
	if seen < 100 {
		t.Fatalf("poucos alvos inválidos exercitados: %d", seen)
	}
}

func checkInvariants(t *testing.T, in Input, g Graph) {
	t.Helper()
	if !validTarget(in.App.Target) {
		if len(g.Nodes) != 1 || len(g.Edges) != 0 || !g.Partial || g.Nodes[0].UID != "" {
			t.Fatalf("alvo hostil: %v", names(g))
		}
		return
	}
	ids := map[string]Node{}
	worst := appdiag.StateNotApplicable
	rows := map[Column]int{}
	allowed := allowedPods(in)
	partial := false
	for _, n := range g.Nodes {
		ids[n.ID] = n
		worst = max(worst, n.State)
		if n.Position.Row != rows[n.Position.Column] || n.Position.Column != columnOf(n.Kind) {
			t.Fatalf("posição %+v", n)
		}
		rows[n.Position.Column]++
		if n.Conflict() && (n.State == appdiag.StateReady || n.Coverage == appdiag.CoverageComplete) {
			t.Fatalf("cópias conflitantes prontas: %+v", n)
		}
		if n.State == appdiag.StateReady && n.Coverage != appdiag.CoverageComplete {
			t.Fatalf("pronto com cobertura %v: %+v", n.Coverage, n)
		}
		if n.Conflict() || n.Coverage != appdiag.CoverageComplete {
			partial = true
		}
		switch {
		case n.Group():
		case n.Kind == KindNode && n.Namespace != "":
			t.Fatalf("%+v", n)
		case n.Kind != KindNode && n.Namespace != "loja":
			t.Fatalf("fora do namespace: %+v", n)
		case n.Kind == KindPod && !allowed[n.UID]:
			t.Fatalf("pod sem dono por UID: %+v", n)
		}
	}
	netCopies := map[string]map[string]bool{}
	for _, row := range in.Network.Pods.Rows {
		if !in.Network.Pods.CurrentRows() || !appdiag.Current(in.App.NetworkSource.Coverage) {
			break
		}
		if row.Ref.Namespace != "loja" || row.Ref.UID == "" || row.Network == nil || row.Network.Pod == nil || row.Network.Truncated || !validName(row.Ref.Name, maxName) || !validUID(row.Ref.UID) || !validVersion(row.Ref.ResourceVersion) {
			continue
		}
		b, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		if netCopies[row.Ref.UID] == nil {
			netCopies[row.Ref.UID] = map[string]bool{}
		}
		netCopies[row.Ref.UID][string(b)] = true
	}
	for _, n := range g.Nodes {
		if n.Kind == KindPod && !n.Group() && len(netCopies[n.UID]) > 1 && !n.Conflict() {
			t.Fatalf("cópias de rede divergentes sem conflito: %+v", n)
		}
	}
	for _, s := range g.Sources {
		if s.Coverage != appdiag.CoverageComplete {
			partial = true
		}
	}
	if len(g.Gaps) > 0 || g.Truncated {
		partial = true
	}
	if in.App.Target.UID == "" {
		for _, n := range g.Nodes {
			if n.Kind == KindPod || n.Kind == KindReplicaSet || n.Kind == KindHPA || n.Kind == KindPDB {
				t.Fatalf("alvo sem UID associou %+v", n)
			}
		}
	}
	if worst == appdiag.StateReady && g.Partial {
		worst = appdiag.StateUnknown
	}
	if g.Partial && g.State == appdiag.StateReady {
		t.Fatalf("grafo parcial pronto: %q", g.Reason)
	}
	checkReason(t, g)
	if len(g.Nodes) > limitOf(in.MaxNodes) || len(g.Edges) > MaxEdges || g.State != worst || partial && !g.Partial {
		t.Fatalf("limites ou estado: %d nós, %d arestas, %v/%v parcial=%v", len(g.Nodes), len(g.Edges), g.State, worst, g.Partial)
	}
	for _, e := range g.Edges {
		from, okf := ids[e.From]
		to, okt := ids[e.To]
		if !okf || !okt {
			t.Fatalf("aresta solta %+v", e)
		}
		if e.Conflict != (from.Conflict() || to.Conflict()) || e.Conflict && e.State == appdiag.StateReady || e.Source == "" {
			t.Fatalf("aresta %+v entre %+v e %+v", e, from, to)
		}
	}
}

func TestTopologyPropertyOrderAndInvariants(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 11))
	bases := []func() Input{healthy, func() Input { return rollout(healthy()) }, func() Input { return large(12) }}
	counts := map[string]int{}
	for i := range 600 {
		in := pick(r, bases)()
		for range r.IntN(7) {
			e := pick(r, edits)
			e.apply(r, &in)
			counts[e.name]++
		}
		a := build(t, shuffled(r, in))
		b := build(t, shuffled(r, in))
		if !reflect.DeepEqual(a, b) {
			t.Fatalf("caso %d depende da ordem:\n%v\n%v", i, a, b)
		}
		checkInvariants(t, in, a)
	}
	for _, e := range edits {
		if counts[e.name] < 20 {
			t.Fatalf("mutador %q pouco exercitado: %d", e.name, counts[e.name])
		}
	}
}
