package desktop

import (
	"encoding/json"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/vynazevedo/lazykube/internal/data"
)

var testNow = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

func TestFacadeExposesOnlyTypedReadMethods(t *testing.T) {
	typ := reflect.TypeFor[*Facade]()
	var names []string
	for i := range typ.NumMethod() {
		m := typ.Method(i)
		names = append(names, m.Name)
		if m.Type.NumIn() != 1 || m.Type.NumOut() != 1 {
			t.Errorf("%s takes no argument and returns one typed value: %v", m.Name, m.Type)
		}
		if out := m.Type.Out(0); out.Kind() != reflect.Struct || out.PkgPath() != typ.Elem().PkgPath() {
			t.Errorf("%s returns a DTO of this package, got %v", m.Name, out)
		}
	}
	if !slices.Equal(names, []string{"Info", "Overview", "Topology"}) {
		t.Fatalf("the bridge allowlist is Info, Overview and Topology, got %v", names)
	}
	for i := range typ.Elem().NumField() {
		if f := typ.Elem().Field(i); f.IsExported() {
			t.Errorf("the facade keeps no exported state: %s", f.Name)
		}
	}
}

func TestDTOsHoldOnlyPlainData(t *testing.T) {
	var walk func(reflect.Type, string)
	seen := map[reflect.Type]bool{}
	walk = func(typ reflect.Type, path string) {
		if seen[typ] {
			return
		}
		seen[typ] = true
		switch typ.Kind() {
		case reflect.Struct:
			for i := range typ.NumField() {
				f := typ.Field(i)
				if !f.IsExported() || f.Tag.Get("json") == "" {
					t.Errorf("%s.%s is exported with an explicit json name", path, f.Name)
				}
				walk(f.Type, path+"."+f.Name)
			}
		case reflect.Slice:
			walk(typ.Elem(), path+"[]")
		case reflect.String, reflect.Int, reflect.Bool:
		default:
			t.Errorf("%s has a non plain type %v", path, typ)
		}
	}
	walk(reflect.TypeFor[Overview](), "Overview")
	walk(reflect.TypeFor[Info](), "Info")
	walk(reflect.TypeFor[Topology](), "Topology")
}

func TestDemoOverviewIsReadOnlyAndBounded(t *testing.T) {
	f := NewDemoFacade("v0.10.0-dev", testNow)
	if i := f.Info(); i != (Info{Schema: Schema, Mode: ModeDemo, ReadOnly: true, Version: "v0.10.0-dev"}) {
		t.Fatalf("info: %+v", i)
	}
	o := f.Overview()
	if o.Schema != Schema || o.Mode != ModeDemo || !o.ReadOnly || o.Context != "demo" {
		t.Fatalf("header: %+v", o)
	}
	if len(o.Incidents) == 0 || len(o.Incidents) > maxIncidents || len(o.Changes) == 0 || len(o.Changes) > maxChanges || len(o.Capacity) != 2 {
		t.Fatalf("bounded lists: %d incidents, %d changes, %d capacity rows", len(o.Incidents), len(o.Changes), len(o.Capacity))
	}
	if o.Incidents[0].Name != "svclb-traefik-8c2f1-6n2vb" || o.Incidents[0].Tone != ToneBad {
		t.Fatalf("the worst incident comes first: %+v", o.Incidents[0])
	}
	cpu := CapacityRow{Resource: "CPU", Requests: "110m", Limits: "550m", Allocatable: "? desconhecido", RequestsOfA: "--", LimitsOfA: "--", Tone: o.Capacity[0].Tone}
	if o.Capacity[0] != cpu {
		t.Fatalf("CPU keeps the reservation of waiting pods and never invents an allocatable: %+v", o.Capacity[0])
	}
	mem := CapacityRow{Resource: "Memória", Requests: "704Mi", Limits: "1.38Gi", Allocatable: "3.8Gi", RequestsOfA: "18%", LimitsOfA: "36%", Tone: o.Capacity[1].Tone}
	if o.Capacity[1] != mem {
		t.Fatalf("memory keeps the reservation of waiting pods: %+v", o.Capacity[1])
	}
	if !reflect.DeepEqual(o, NewDemoFacade("v0.10.0-dev", testNow).Overview()) {
		t.Fatal("the demo overview is deterministic")
	}
}

func TestOverviewNeverCarriesFreeTextOrSecrets(t *testing.T) {
	b, err := json.Marshal(NewDemoFacade("dev", testNow).Overview())
	if err != nil {
		t.Fatal(err)
	}
	out := string(b)
	for _, sentinel := range []string{
		"Killed process", "Failed to pull image", "Back-off restarting", "Readiness probe failed",
		"registry.local", "10.42.0.", "demo-user", "demo-cluster", "kubeconfig", "token", "password", "<", ">", "javascript:",
	} {
		if strings.Contains(out, sentinel) {
			t.Errorf("the overview DTO carries %q", sentinel)
		}
	}
}

func TestOverviewCopiesAreIndependent(t *testing.T) {
	f := NewDemoFacade("dev", testNow)
	a := f.Overview()
	a.Incidents[0].Name = "changed"
	a.Changes[0].Reason = "changed"
	a.Capacity[0].Requests = "changed"
	a.PodHealth[0].Value = -1
	if b := f.Overview(); b.Incidents[0].Name == "changed" || b.Changes[0].Reason == "changed" || b.Capacity[0].Requests == "changed" || b.PodHealth[0].Value == -1 {
		t.Fatal("a caller never mutates the facade state")
	}
}

func TestCleanStripsControlAndBidiAndBoundsLength(t *testing.T) {
	for in, want := range map[string]string{
		"plain":                        "plain",
		"\x1b[31mred\x1b[0m":           "red",
		"a\u202eb":                     "ab",
		"tab\there":                    "tab    here",
		"line\nbreak":                  "linebreak",
		"  padded  ":                   "padded",
		"\x1b]8;;https://x\x07link":    "link",
		strings.Repeat("x", maxText+5): strings.Repeat("x", maxText-1) + "…",
	} {
		if got := clean(in); got != want {
			t.Errorf("clean(%q) = %q, want %q", in, got, want)
		}
	}
	for _, s := range []string{"\x00\x01\x7f", "\u200b\u2066x\u2069", strings.Repeat("é", 500)} {
		got := clean(s)
		if utf8.RuneCountInString(got) > maxText {
			t.Errorf("clean keeps at most %d runes: %d", maxText, utf8.RuneCountInString(got))
		}
		for _, r := range got {
			if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
				t.Errorf("clean(%q) keeps %U", s, r)
			}
		}
	}
}

func TestQuantityAndAgeParsersRejectGarbage(t *testing.T) {
	for in, want := range map[string]bool{"3.8Gi": true, "512Mi": true, "": false, "-1Gi": false, "1e30Gi": false, "NaNGi": false, "3.8": false, "3.8Ti": false} {
		if got := quantityBytes(in).Known; got != want {
			t.Errorf("quantityBytes(%q).Known = %v", in, got)
		}
	}
	for in, want := range map[string]int64{"8s": 8, "2m": 120, "1h": 3600, "12d": 12 * 86400} {
		if got := ageSeconds(in); got != want {
			t.Errorf("ageSeconds(%q) = %d", in, got)
		}
	}
	for _, in := range []string{"", "s", "-1m", "9223372036854775807d", "3w", "xm"} {
		if got := ageSeconds(in); got != 1<<63-1 {
			t.Errorf("ageSeconds(%q) sorts last, got %d", in, got)
		}
	}
}

func TestFacadeCannotReachTheClusterOrTheShell(t *testing.T) {
	if testing.Short() {
		t.Skip("lists package dependencies with the go tool")
	}
	out, err := exec.Command("go", "list", "-deps", ".").Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, dep := range strings.Fields(string(out)) {
		for _, forbidden := range []string{"k8s.io/client-go", "github.com/vynazevedo/lazykube/internal/kube", "github.com/vynazevedo/lazykube/internal/guard", "github.com/vynazevedo/lazykube/internal/app", "os/exec", "net/http", "github.com/wailsapp"} {
			if dep == forbidden || strings.HasPrefix(dep, forbidden+"/") {
				t.Errorf("the facade imports %s", dep)
			}
		}
	}
}

func TestDemoPhaseIsTheKubernetesPhaseNotTheVisualStatus(t *testing.T) {
	snap := data.NewDemo().Snapshot()
	if len(snap.Pods) != len(demoPhases) {
		t.Fatalf("every demo pod needs an explicit phase: %d pods, %d phases", len(snap.Pods), len(demoPhases))
	}
	waiting := 0
	for _, p := range snap.Pods {
		phase, ok := demoPhases[p.Key()]
		if !ok {
			t.Fatalf("demo pod %s has no explicit phase", p.Key())
		}
		if demoPhase(p) != phase {
			t.Fatalf("%s: phase %s, want %s", p.Key(), demoPhase(p), phase)
		}
		if p.Status == data.StatusFailed {
			waiting++
			if phase == data.PodPhaseFailed || phase == data.PodPhaseSucceeded {
				t.Errorf("%s shows %s (%s) but its pod is not terminal: phase %s", p.Key(), p.Status, p.Reason, phase)
			}
		}
	}
	if waiting != 2 {
		t.Fatalf("the demo has two failing-but-waiting pods, saw %d", waiting)
	}
	if got := demoPhase(data.Pod{Namespace: "x", Name: "novo"}); got != data.PodPhaseUnknown {
		t.Fatalf("a pod without a declared phase must stay unknown, got %s", got)
	}
	reserved := 0
	for _, p := range demoCapacity(snap, testNow).Pods {
		if !p.Terminal() {
			reserved++
		}
	}
	if reserved != 11 {
		t.Fatalf("eleven non-terminal demo pods reserve capacity, saw %d", reserved)
	}
}
