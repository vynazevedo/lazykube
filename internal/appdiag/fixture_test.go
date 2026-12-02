package appdiag

import (
	"context"
	"testing"
	"time"

	"github.com/vynazevedo/lazykube/internal/netpath"
)

var (
	base     = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	complete = Source{Coverage: CoverageComplete, Revision: "100", ObservedAt: base.Add(10 * time.Minute)}
)

func at(min, sec int) time.Time {
	return base.Add(time.Duration(min)*time.Minute + time.Duration(sec)*time.Second)
}

func readyPod(name string) Pod {
	return Pod{
		Namespace: "apps", Name: name, UID: "uid-" + name, ResourceVersion: "41", OwnerUID: "rs-5",
		Labels: map[string]string{"app": "api"}, Phase: "Running", Ready: condTrue, Scheduled: condTrue,
		Containers:    []Container{{Name: "api", Restarts: 0, RestartsAtStart: N(0), Readiness: true, Liveness: true}},
		ObservedSince: at(0, 0),
	}
}

func okRoute(title string) netpath.Route {
	return netpath.Route{Title: title, Steps: []netpath.Step{
		{Kind: netpath.StepService, Status: netpath.StatusOK, Evidence: "api"},
		{Kind: netpath.StepEndpoints, Status: netpath.StatusOK, Evidence: "3 prontos"},
	}}
}

func healthy() Input {
	dep := &Controller{
		Kind: KindDeployment, Namespace: "apps", Name: "api", UID: "dep-1", ResourceVersion: "42",
		Generation: 8, ObservedGeneration: 8, Desired: N(3), Updated: N(3), Ready: N(3), Available: N(3),
		Revision: "5", Images: []Image{{Container: "api", Image: "api:v2"}},
		Conditions: []Condition{{Type: "Progressing", Status: condTrue, Reason: "NewReplicaSetAvailable", At: at(1, 0)}},
	}
	return Input{
		Target:           Target{Kind: KindDeployment, Namespace: "apps", Name: "api", UID: "dep-1", ResourceVersion: "42", Session: 3},
		Opened:           at(5, 0),
		Controller:       dep,
		ControllerSource: complete,
		ReplicaSets:      []ReplicaSet{{Namespace: "apps", Name: "api-5", UID: "rs-5", OwnerUID: "dep-1", Revision: "5", Replicas: N(3), Ready: N(3)}},
		ReplicaSetSource: complete,
		JobSource:        complete,
		Pods:             []Pod{readyPod("api-a"), readyPod("api-b"), readyPod("api-c")},
		PodSource:        complete,
		EventSource:      complete,
		HPASource:        complete,
		PDBSource:        complete,
		QuotaSource:      complete,
		LimitSource:      complete,
		Network:          &netpath.Report{Routes: []netpath.Route{okRoute("Ingress apps/api api.example.com /")}},
		NetworkSource:    complete,
	}
}

func analyze(t *testing.T, in Input) Report {
	t.Helper()
	r, err := Analyze(context.Background(), in, at(10, 0))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func link(t *testing.T, r Report, id LinkID) Link {
	t.Helper()
	l, ok := r.Link(id)
	if !ok {
		t.Fatalf("link %s ausente em %+v", id, r)
	}
	return l
}

func warning(uid, involved, reason, msg string, last time.Time) Event {
	return Event{UID: uid, Type: typeWarning, Reason: reason, Message: msg, InvolvedKind: "Pod", InvolvedUID: involved, FieldPath: "spec.containers{api}", Count: 3, First: last.Add(-time.Minute), Last: last, Observed: last.Add(2 * time.Second)}
}

func podAt(in *Input, name string) *Pod {
	for i := range in.Pods {
		if in.Pods[i].Name == name {
			return &in.Pods[i]
		}
	}
	panic(name)
}
