package appdiag

import (
	"reflect"
	"strings"
	"testing"

	"github.com/vynazevedo/lazykube/internal/netpath"
)

func TestLynxR5FailedControllerCopyKeepsFailure(t *testing.T) {
	active := *jobWithCopy().Controller
	failed := active
	failed.Conditions = []Condition{{Type: "Failed", Status: condTrue, Reason: "BackoffLimitExceeded", At: at(9, 0)}}
	var reports []Report
	for _, pair := range [][2]Controller{{active, failed}, {failed, active}} {
		in := jobWithCopy()
		c := pair[0]
		in.Controller, in.Jobs = &c, []Controller{pair[1]}
		r := analyze(t, in)
		l := link(t, r, LinkRollout)
		if l.State != StateBroken || l.Text != "Job falhou: BackoffLimitExceeded observado." || !hasEvidence(l, "cópia 2 de 2") {
			t.Fatalf("%+v", l)
		}
		reports = append(reports, r)
	}
	if !reflect.DeepEqual(reports[0], reports[1]) {
		t.Fatal("o campo onde cada cópia chegou mudou o relatório")
	}
}

func TestLynxR5ContainerProbeConflictDoesNotLoseFailure(t *testing.T) {
	for _, first := range []bool{true, false} {
		in := healthy()
		ct := in.Pods[0].Containers[0]
		other := ct
		other.Readiness = false
		in.Pods[0].Containers = []Container{ct, other}
		if !first {
			in.Pods[0].Containers = []Container{other, ct}
		}
		in.Pods[0].Ready = condFalse
		in.Events = []Event{warning("probe", in.Pods[0].UID, "Unhealthy", "Readiness probe failed: 503", at(9, 0))}
		l := link(t, analyze(t, in), LinkProbes)
		if l.State != StateBroken || !strings.HasPrefix(l.Text, "Readiness falhou") {
			t.Fatalf("%+v", l)
		}
	}
}

func TestEveryCopyContributesItsFailure(t *testing.T) {
	t.Run("crash numa copia do pod", func(t *testing.T) {
		in := healthy()
		p := in.Pods[0]
		p.ResourceVersion = "50"
		p.Ready = condFalse
		p.Containers = []Container{{Name: "api", WaitingReason: "CrashLoopBackOff"}}
		in.Pods = append(in.Pods, p)
		l := link(t, analyze(t, in), LinkPods)
		if l.State != StateBroken || !strings.Contains(l.Text, "CrashLoopBackOff") {
			t.Fatalf("%+v", l)
		}
	})
	t.Run("condicao de hpa numa copia", func(t *testing.T) {
		in := withHPA()
		h := in.HPAs[0]
		h.Conditions = []Condition{{Type: "AbleToScale", Status: condFalse, Reason: "FailedGetScale"}}
		in.HPAs = append(in.HPAs, h)
		l := link(t, analyze(t, in), LinkHPA)
		if l.State != StateAttention || !strings.Contains(l.Text, "FailedGetScale") {
			t.Fatalf("%+v", l)
		}
	})
	t.Run("rota quebrada numa copia", func(t *testing.T) {
		in := healthy()
		r := route(in.Network.Routes[0].Title, netpath.StatusBroken, netpath.StepEndpoints, "no endpoints")
		in.Network.Routes = append(in.Network.Routes, r)
		rep := analyze(t, in)
		if len(rep.Routes) != 1 || rep.Routes[0].State != StateBroken || link(t, rep, LinkNetwork).State != StateBroken {
			t.Fatalf("%+v", rep.Routes)
		}
	})
	t.Run("replicaset novo sem prontos numa copia", func(t *testing.T) {
		in := healthy()
		in.Controller.Revision = "6"
		rs := ReplicaSet{Namespace: "apps", Name: "api-6", UID: "rs-6", OwnerUID: "dep-1", Revision: "6", Replicas: N(2), Ready: N(2)}
		zero := rs
		zero.Ready = N(0)
		in.ReplicaSets = append(in.ReplicaSets, rs, zero)
		l := link(t, analyze(t, in), LinkRollout)
		if l.State != StateAttention || !hasEvidence(l, "0/2 prontas") {
			t.Fatalf("%+v", l)
		}
	})
}
