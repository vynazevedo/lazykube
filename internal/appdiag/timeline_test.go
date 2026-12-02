package appdiag

import (
	"fmt"
	"testing"
	"time"
)

func timelineInput() Input {
	in := healthy()
	prev := *in.Controller
	prev.Images = []Image{{Container: "api", Image: "api:v1"}}
	in.Previous = &prev
	in.ControllerSource.ObservedAt = at(2, 0)
	in.Controller.Conditions = []Condition{{Type: "Progressing", Status: condFalse, Reason: "ProgressDeadlineExceeded", At: at(8, 0)}}
	in.Events = []Event{
		warning("ev-old", "uid-api-a", "Unhealthy", "Readiness probe failed: 503", at(4, 10)),
		warning("ev-before", "uid-api-b", "BackOff", "Back-off restarting failed container", at(1, 0)),
		warning("ev-ancient", "uid-api-b", "BackOff", "Back-off restarting failed container", base.Add(-30*time.Minute)),
		warning("ev-future", "uid-api-c", "Unhealthy", "Readiness probe failed: 503", at(14, 0)),
	}
	in.Events[0].Observed = at(4, 12)
	podAt(&in, "api-c").Containers[0].LastTerminated = &Termination{Reason: "Error", ExitCode: 1}
	return in
}

func entryByID(t *testing.T, es []Entry, id string) Entry {
	t.Helper()
	for _, e := range es {
		if e.ID == id {
			return e
		}
	}
	t.Fatalf("entrada %s ausente em %+v", id, es)
	return Entry{}
}

func TestTimelineOrdersByOriginAndGroupsMissingTimesLast(t *testing.T) {
	r := analyze(t, timelineInput())
	var ids []string
	for _, e := range r.Timeline {
		ids = append(ids, e.ID)
	}
	want := []string{"ev-before", "imagem/api", "ev-old", "condição/Progressing", "ev-future", "encerramento/api"}
	if fmt.Sprint(ids) != fmt.Sprint(want) {
		t.Fatalf("ordem %v, quero %v", ids, want)
	}
	if last := r.Timeline[len(r.Timeline)-1]; last.Timed() {
		t.Fatalf("entrada sem hora deveria ir para o grupo final: %+v", last)
	}
}

func TestTimelineKeepsServerAndObservedTimesApart(t *testing.T) {
	r := analyze(t, timelineInput())
	e := entryByID(t, r.Timeline, "ev-old")
	if !e.ServerAt.Equal(at(4, 10)) || !e.ObservedAt.Equal(at(4, 12)) {
		t.Fatalf("origem e recebimento misturados: %+v", e)
	}
	img := entryByID(t, r.Timeline, "imagem/api")
	if !img.ServerAt.IsZero() || !img.ObservedAt.Equal(at(2, 0)) {
		t.Fatalf("mudança de imagem não tem hora de servidor: %+v", img)
	}
}

func TestTimelineMarksPreexistingFutureAndSeries(t *testing.T) {
	r := analyze(t, timelineInput())
	old := entryByID(t, r.Timeline, "ev-old")
	if !old.Preexisting || old.Count != 3 || old.Future {
		t.Fatalf("evento anterior à abertura: %+v", old)
	}
	if f := entryByID(t, r.Timeline, "ev-future"); !f.Future || f.Preexisting {
		t.Fatalf("relógio futuro deve ser sinalizado: %+v", f)
	}
	for _, e := range r.Timeline {
		if e.ID == "ev-ancient" {
			t.Fatalf("entrada fora da janela de %s: %+v", TimelineWindow, e)
		}
	}
}

func TestTimelineAssociatesOnlyWithinTheAnchoredGap(t *testing.T) {
	r := analyze(t, timelineInput())
	cases := map[string]bool{"ev-before": false, "ev-old": true, "condição/Progressing": false, "imagem/api": false, "encerramento/api": false}
	for id, want := range cases {
		if got := entryByID(t, r.Timeline, id).Associated; got != want {
			t.Fatalf("%s associado %v, quero %v", id, got, want)
		}
	}
}

func TestTimelineHasNoBaselineFromAnotherUID(t *testing.T) {
	in := timelineInput()
	in.Previous.UID = "dep-0"
	for _, e := range analyze(t, in).Timeline {
		if e.Kind == EntryImage || e.Associated {
			t.Fatalf("baseline de outro UID virou mudança: %+v", e)
		}
	}
}

func TestTimelineCapKeepsTheNewestEntries(t *testing.T) {
	var es []Entry
	for i := range MaxTimeline + 50 {
		es = append(es, entry(EntryWarning, "uid", fmt.Sprintf("ev-%03d", i), at(0, 0).Add(time.Duration(i)*time.Second), time.Time{}, "Warning"))
	}
	es = append(es, entry(EntryTermination, "uid", "sem-hora", time.Time{}, time.Time{}, "encerrado"))
	got, cut := window(es, at(10, 0))
	if len(got) != MaxTimeline || !cut {
		t.Fatalf("timeline %d, truncado %v", len(got), cut)
	}
	if got[0].ID != "ev-050" || got[len(got)-1].ID != fmt.Sprintf("ev-%03d", MaxTimeline+49) {
		t.Fatalf("corte deveria descartar as mais antigas: %s .. %s", got[0].ID, got[len(got)-1].ID)
	}
}
