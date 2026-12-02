package appdiag

import (
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/vynazevedo/lazykube/internal/netpath"
)

const (
	osc8   = "\x1b]8;;https://evil.example\x07clique\x1b]8;;\x07"
	csi    = "\x1b[2J\x1b[31mvermelho\x1b[0m"
	bidi   = "abc\u202eFDP.exe\u2066x\u2069\u200f"
	html   = "<script>alert(1)</script><img src=x onerror=alert(2)>"
	breaks = "linha1\nlinha2\r\nlinha3\tfim\x00\x7f\u0085"
)

var hostile = []string{osc8, csi, bidi, html, breaks, strings.Repeat("A", 5000), strings.Repeat("é", 3000)}

func hostileInput(payload string) Input {
	in := busy()
	in.Target.Name, in.Target.ResourceVersion = payload, payload
	in.Controller.Images = []Image{{Container: "api", Image: payload}}
	in.Controller.Conditions = []Condition{{Type: "Progressing", Status: condFalse, Reason: "ProgressDeadlineExceeded", Message: payload, At: at(8, 0)}}
	in.ControllerSource.ObservedAt = at(9, 0)
	in.Controller.Name, in.Controller.ResourceVersion = payload, payload
	for i := range in.Pods {
		p := &in.Pods[i]
		p.Name, p.ResourceVersion = payload+p.Name, payload
		p.Containers[0].LastTerminated = &Termination{Reason: payload, ExitCode: 2, FinishedAt: at(7, 0)}
		if len(p.Containers) > 1 {
			p.Containers[1].Name = payload
		}
	}
	pending := &in.Pods[1]
	pending.Scheduled, pending.Phase = condFalse, podPending
	in.Events = append(in.Events, Event{UID: payload, Type: typeWarning, Reason: "FailedScheduling", Message: "0/3 nodes: " + payload, InvolvedKind: payload, InvolvedUID: pending.UID, Count: 1, Last: at(6, 0)})
	in.Events = append(in.Events, Event{UID: "ev-q", Type: typeWarning, Reason: "FailedCreate", Message: "pods is forbidden: exceeded quota: " + payload + ", requested: cpu=1", InvolvedKind: "ReplicaSet", InvolvedUID: "rs-5", Count: 1, Last: at(6, 0)})
	in.HPAs[1].Conditions = []Condition{{Type: "ScalingActive", Status: condFalse, Reason: payload}}
	in.HPAs[1].Name, in.HPAs[1].TargetName = payload, payload
	in.PDBs[1].UnhealthyPolicy, in.PDBs[1].Name = payload, payload
	in.Quotas = append(in.Quotas, Quota{Name: payload, UID: payload, Hard: map[string]string{payload: payload}, Used: map[string]string{payload: payload}})
	in.Network = &netpath.Report{Routes: []netpath.Route{
		route(payload, netpath.StatusBroken, netpath.StepService, payload),
		route("Ingress "+payload, netpath.StatusDraining, netpath.StepEndpoints, payload),
	}}
	return in
}

func eachString(v reflect.Value, path string, visit func(path, s string)) {
	switch v.Kind() {
	case reflect.String:
		visit(path, v.String())
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			eachString(v.Elem(), path, visit)
		}
	case reflect.Struct:
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() {
				eachString(v.Field(i), path+"."+v.Type().Field(i).Name, visit)
			}
		}
	case reflect.Slice, reflect.Array:
		for i := range v.Len() {
			eachString(v.Index(i), path+"[]", visit)
		}
	case reflect.Map:
		iter := v.MapRange()
		for iter.Next() {
			eachString(iter.Key(), path+"{k}", visit)
			eachString(iter.Value(), path+"{v}", visit)
		}
	}
}

func unsafeRune(r rune) bool {
	switch {
	case r < 0x20, r >= 0x7f && r <= 0x9f:
		return true
	case r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069, r == 0x200e, r == 0x200f, r == 0x061c:
		return true
	}
	return r == utf8.RuneError
}

func TestClusterTextIsSanitizedAndBoundedEverywhere(t *testing.T) {
	for _, payload := range hostile {
		r := analyze(t, hostileInput(payload))
		strings := 0
		eachString(reflect.ValueOf(r), "Report", func(path, s string) {
			strings++
			if !utf8.ValidString(s) {
				t.Fatalf("%s: UTF-8 inválido %q", path, s)
			}
			if len(s) > MaxText {
				t.Fatalf("%s: %d bytes acima de %d", path, len(s), MaxText)
			}
			for _, c := range s {
				if unsafeRune(c) {
					t.Fatalf("%s: caractere de controle ou bidi %U em %q", path, c, s)
				}
			}
		})
		if strings < 50 {
			t.Fatalf("varredura cobriu só %d strings", strings)
		}
	}
}

func TestHTMLStaysLiteralTextInTheReport(t *testing.T) {
	r := analyze(t, hostileInput(html))
	found := false
	eachString(reflect.ValueOf(r), "Report", func(_, s string) {
		if strings.Contains(s, html) {
			found = true
		}
		if strings.Contains(s, "&lt;") || strings.Contains(s, "&amp;") {
			t.Fatalf("o motor não deve escapar para um formato de saída: %q", s)
		}
	})
	if !found {
		t.Fatal("o texto com marcação deve chegar intacto como texto ao renderizador")
	}
}

func TestLongClusterTextKeepsTheMandatoryCaveats(t *testing.T) {
	r := analyze(t, hostileInput(strings.Repeat("A", 5000)))
	if l := link(t, r, LinkScheduling); l.State != StateBroken || !strings.HasSuffix(l.Text, "; elegibilidade completa não avaliada.") {
		t.Fatalf("agendamento perdeu a ressalva: %s %q", l.State, l.Text)
	}
	if l := link(t, r, LinkAdmission); l.State != StateBroken || !strings.HasPrefix(l.Text, "Criação recusada por quota segundo evento: AAA") || !strings.HasSuffix(l.Text, "….") {
		t.Fatalf("recusa de quota: %s %q", l.State, l.Text)
	}
	if l := link(t, r, LinkHPA); l.State != StateAttention || !strings.HasSuffix(l.Text, "…; última escala não informada.") {
		t.Fatalf("hpa: %s %q", l.State, l.Text)
	}
	for _, rv := range r.Routes {
		if !strings.HasSuffix(rv.Verdict, "Tráfego não testado.") && !strings.HasSuffix(rv.Verdict, "; o tráfego não foi testado.") {
			t.Fatalf("rota perdeu a ressalva de tráfego: %q", rv.Verdict)
		}
	}
	if !hasEvidence(link(t, r, LinkRollout), "; associação temporal, não causa confirmada.") {
		t.Fatal("mudança de imagem perdeu a ressalva de associação")
	}
	if !strings.HasSuffix(r.Verdict, "Cobertura parcial; pode haver outros bloqueios.") && r.Partial {
		t.Fatalf("veredito parcial perdeu a ressalva: %q", r.Verdict)
	}
	in := hostileInput(strings.Repeat("A", 5000))
	in.Pods[1].Scheduled, in.Pods[1].Phase = condTrue, "Running"
	in.PodSource = Source{Coverage: CoveragePartial}
	r = analyze(t, in)
	if !strings.HasSuffix(r.Verdict, " Cobertura parcial; pode haver outros bloqueios.") || len(r.Verdict) > MaxText {
		t.Fatalf("veredito parcial com texto longo: %d bytes %q", len(r.Verdict), r.Verdict)
	}
}

func TestHostileTextDoesNotChangeTheClassification(t *testing.T) {
	want := analyze(t, busy())
	in := busy()
	in.Events = append(in.Events, warning("ev-x", "uid-api-01", "Normal", "Readiness probe failed\x1b[2J exceeded quota: x Insufficient cpu", at(5, 0)))
	in.Events[len(in.Events)-1].Type = "Normal"
	got := analyze(t, in)
	if got.First != want.First || got.Verdict != want.Verdict {
		t.Fatalf("evento Normal com texto hostil mudou o veredito: %q", got.Verdict)
	}
}

func TestTargetIdentityIsSanitizedInTheReport(t *testing.T) {
	for _, payload := range hostile {
		in := healthy()
		in.Target = Target{Kind: Kind(payload), Namespace: payload, Name: payload, UID: payload, ResourceVersion: payload}
		r := analyze(t, in)
		eachString(reflect.ValueOf(r.Target), "Target", func(path, s string) {
			if len(s) > MaxText || !utf8.ValidString(s) || strings.ContainsFunc(s, unsafeRune) {
				t.Fatalf("%s não sanitizado: %q", path, s)
			}
		})
		if r.Verdict == "Pronto nos objetos observados; tráfego não testado." {
			t.Fatal("alvo sem relação com os objetos lidos não pode ficar pronto")
		}
	}
}
