package timemachine

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/tools/cache"
)

const sentinel = "SENTINEL-7Q2"

func secretSentinel(i int) string { return fmt.Sprintf("%s-secret-%d", sentinel, i) }

func fixedClock() Clock {
	return ClockFunc(func() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) })
}

func openUsed(j *Journal) int64 {
	n, _ := openCost(j.ledger.limit).sum()
	return n + workCost
}

func newTestJournal(t *testing.T, budget int64) *Journal {
	t.Helper()
	if budget == 0 {
		budget = DefaultBudget
	}
	l, err := newLedger(budget)
	if err != nil {
		t.Fatal(err)
	}
	j, err := openJournal(fixedClock(), Options{}, l)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func dirtyMeta(name, uid string) metav1.ObjectMeta {
	return metav1.ObjectMeta{
		Namespace: "ns", Name: name, UID: types.UID(uid), ResourceVersion: "7", Generation: 3,
		Labels:          map[string]string{"owner": sentinel + "-label"},
		Annotations:     map[string]string{"kubectl.kubernetes.io/last-applied-configuration": `{"password":"` + sentinel + `-annotation"}`},
		ManagedFields:   []metav1.ManagedFieldsEntry{{Manager: sentinel + "-manager", FieldsV1: metav1.NewFieldsV1(sentinel + "-fields")}},
		OwnerReferences: []metav1.OwnerReference{{Name: sentinel + "-owner", UID: "owner-uid"}},
		Finalizers:      []string{sentinel + "-finalizer"},
	}
}

func dirtyContainer() corev1.Container {
	probe := &corev1.Probe{ProbeHandler: corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/" + sentinel + "-probe", Port: intstr.FromInt32(80), HTTPHeaders: []corev1.HTTPHeader{{Name: "Authorization", Value: sentinel + "-header"}}}}}
	return corev1.Container{
		Name: "app", Image: "registry." + sentinel + ".example/app:" + sentinel + "-image",
		Command: []string{"sh", "-c", sentinel + "-command"}, Args: []string{sentinel + "-args"},
		Env:            []corev1.EnvVar{{Name: "DB_PASSWORD", Value: sentinel + "-env"}, {Name: "TOKEN", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: sentinel + "-secretref"}, Key: "k"}}}},
		EnvFrom:        []corev1.EnvFromSource{{SecretRef: &corev1.SecretEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: sentinel + "-envfrom"}}}},
		LivenessProbe:  probe,
		ReadinessProbe: probe,
		VolumeMounts:   []corev1.VolumeMount{{Name: "v", MountPath: "/" + sentinel + "-mount"}},
	}
}

func dirtyPodSpec() corev1.PodSpec {
	return corev1.PodSpec{
		Containers:     []corev1.Container{dirtyContainer()},
		InitContainers: []corev1.Container{dirtyContainer()},
		Volumes:        []corev1.Volume{{Name: "v", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: sentinel + "-volume"}}}},
		NodeName:       "node-a",
	}
}

func dirtyObjects() []any {
	replicas := int32(2)
	return []any{
		&corev1.Pod{ObjectMeta: dirtyMeta("pod", "uid-pod"), Spec: dirtyPodSpec(), Status: corev1.PodStatus{
			Phase: corev1.PodRunning, Message: sentinel + "-status-message", Reason: sentinel + "-status-reason", PodIP: "10.9.9.9", HostIP: "10.8.8.8",
			Conditions:        []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue, Message: sentinel + "-condition"}},
			ContainerStatuses: []corev1.ContainerStatus{{Name: "app", Ready: true, RestartCount: 2, Image: sentinel + "-status-image", ImageID: sentinel + "-image-id", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Message: sentinel + "-termination"}}}},
		}},
		&appsv1.Deployment{ObjectMeta: dirtyMeta("deploy", "uid-deploy"), Spec: appsv1.DeploymentSpec{Replicas: &replicas, Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": sentinel + "-selector"}}, Template: corev1.PodTemplateSpec{ObjectMeta: dirtyMeta("tpl", "uid-tpl"), Spec: dirtyPodSpec()}},
			Status: appsv1.DeploymentStatus{Conditions: []appsv1.DeploymentCondition{{Type: appsv1.DeploymentProgressing, Message: sentinel + "-deploy-condition"}}}},
		&appsv1.StatefulSet{ObjectMeta: dirtyMeta("sts", "uid-sts"), Spec: appsv1.StatefulSetSpec{Replicas: &replicas, Template: corev1.PodTemplateSpec{Spec: dirtyPodSpec()}}},
		&appsv1.DaemonSet{ObjectMeta: dirtyMeta("ds", "uid-ds"), Spec: appsv1.DaemonSetSpec{Template: corev1.PodTemplateSpec{Spec: dirtyPodSpec()}}},
		&corev1.Node{ObjectMeta: dirtyMeta("node", "uid-node"), Status: corev1.NodeStatus{
			Addresses:  []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: sentinel + "-address"}},
			NodeInfo:   corev1.NodeSystemInfo{OSImage: sentinel + "-os", KernelVersion: sentinel + "-kernel"},
			Images:     []corev1.ContainerImage{{Names: []string{sentinel + "-cached-image"}}},
			Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue, Message: sentinel + "-node-message"}},
			Capacity:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("4"), corev1.ResourceMemory: resource.MustParse("8Gi")},
		}},
		&corev1.Namespace{ObjectMeta: dirtyMeta("namespace", "uid-namespace"), Status: corev1.NamespaceStatus{Phase: corev1.NamespaceActive, Conditions: []corev1.NamespaceCondition{{Message: sentinel + "-ns-message"}}}},
	}
}

func forbiddenObjects() []any {
	return []any{
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: secretSentinel(1), UID: types.UID(secretSentinel(2))}, Data: map[string][]byte{"password": []byte(secretSentinel(3))}, StringData: map[string]string{"token": secretSentinel(4)}},
		&metav1.PartialObjectMetadata{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"}, ObjectMeta: metav1.ObjectMeta{Name: secretSentinel(5), UID: types.UID(secretSentinel(6))}},
		&unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "Secret", "metadata": map[string]any{"name": secretSentinel(7), "uid": secretSentinel(8)}, "data": map[string]any{"k": secretSentinel(9)}}},
		cache.DeletedFinalStateUnknown{Key: "ns/x", Obj: &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: secretSentinel(10), UID: types.UID(secretSentinel(11))}}},
	}
}

func unsupportedObjects() []any {
	return []any{
		&corev1.ConfigMap{ObjectMeta: dirtyMeta("cm", sentinel+"-cm-uid"), Data: map[string]string{"config": sentinel + "-configmap"}, BinaryData: map[string][]byte{"b": []byte(sentinel + "-binary")}},
		&corev1.Event{ObjectMeta: dirtyMeta("event", sentinel+"-event-uid"), Message: sentinel + "-event-message"},
		&corev1.Service{ObjectMeta: dirtyMeta("svc", sentinel+"-svc-uid"), Spec: corev1.ServiceSpec{ClusterIP: sentinel + "-cluster-ip"}},
		&metav1.PartialObjectMetadata{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"}, ObjectMeta: dirtyMeta("partial", sentinel+"-partial-uid")},
		"plain string " + sentinel,
		nil,
	}
}

func allRecords(j *Journal) []Record {
	var out []Record
	for {
		page := j.Records(len(out), MaxPage)
		if len(page) == 0 {
			return out
		}
		out = append(out, page...)
	}
}

func exposed(t *testing.T, j *Journal, errs []error) string {
	t.Helper()
	records := allRecords(j)
	if len(records) > MaxPage {
		t.Fatal("exposed reads one page of changes")
	}
	raw, err := json.Marshal(records)
	if err != nil {
		t.Fatal(err)
	}
	changes := j.Changes(1000)
	parts := []string{string(raw), fmt.Sprintf("%#v", records), fmt.Sprintf("%#v", changes), fmt.Sprintf("%#v", j.Usage())}
	for _, c := range changes {
		parts = append(parts, c.Summary())
	}
	for _, err := range errs {
		if err != nil {
			parts = append(parts, err.Error())
		}
	}
	return strings.Join(parts, "\n")
}

func TestSentinelsNeverReachTheJournal(t *testing.T) {
	j := newTestJournal(t, 0)
	var errs []error
	for _, o := range dirtyObjects() {
		if err := j.Upsert(o); err != nil {
			t.Fatal(err)
		}
	}
	for _, o := range append(forbiddenObjects(), unsupportedObjects()...) {
		errs = append(errs, j.Upsert(o), j.Delete(o))
	}
	for _, o := range dirtyObjects() {
		errs = append(errs, j.Delete(o))
	}
	out := exposed(t, j, errs)
	if strings.Contains(out, sentinel) {
		i := strings.Index(out, sentinel)
		t.Fatalf("sentinel exposed: %q", out[max(0, i-80):min(len(out), i+80)])
	}
	if strings.Contains(out, "10.9.9.9") || strings.Contains(out, "10.8.8.8") || strings.Contains(out, "uid-pod") || strings.Contains(out, "node-a") {
		t.Fatal("addresses, UIDs or node names leaked into records or changes")
	}
	u := j.Usage()
	if u.Forbidden != 8 || u.Unsupported != 12 || u.Records != 12 || u.Objects != 6 {
		t.Fatalf("%+v", u)
	}
}

func TestSecretIsRefusedBeforeAnything(t *testing.T) {
	for _, o := range forbiddenObjects() {
		j := newTestJournal(t, 0)
		for _, err := range []error{j.Upsert(o), j.Delete(o)} {
			if !errors.Is(err, ErrForbidden) {
				t.Fatalf("%T: %v", o, err)
			}
		}
		if u := j.Usage(); u.Records != 0 || u.Objects != 0 || u.Used != openUsed(j) || u.Forbidden != 2 || j.ids.live != 0 {
			t.Fatalf("%T: %+v", o, u)
		}
	}
}

func TestRecordsHoldNoText(t *testing.T) {
	j := newTestJournal(t, 0)
	for _, o := range dirtyObjects() {
		if err := j.Upsert(o); err != nil {
			t.Fatal(err)
		}
	}
	var walk func(path string, v any)
	walk = func(path string, v any) {
		switch x := v.(type) {
		case string:
			if path != ".At" {
				t.Fatalf("text at %s: %q", path, x)
			}
		case map[string]any:
			for k, e := range x {
				walk(path+"."+k, e)
			}
		case []any:
			for _, e := range x {
				walk(path, e)
			}
		}
	}
	for _, r := range allRecords(j) {
		raw, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		var decoded any
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatal(err)
		}
		walk("", decoded)
	}
}

func TestOmissionsExplainWhatWasDropped(t *testing.T) {
	j := newTestJournal(t, 0)
	objs := dirtyObjects()
	for _, o := range objs {
		if err := j.Upsert(o); err != nil {
			t.Fatal(err)
		}
	}
	want := map[Kind]Omission{
		KindPod:         OmitLabels | OmitAnnotations | OmitEnv | OmitCommand | OmitImage | OmitProbes | OmitVolumes | OmitMessages | OmitAddresses,
		KindDeployment:  OmitLabels | OmitAnnotations | OmitEnv | OmitCommand | OmitImage | OmitProbes | OmitVolumes | OmitMessages | OmitSelector,
		KindStatefulSet: OmitLabels | OmitAnnotations | OmitEnv | OmitCommand | OmitImage | OmitProbes | OmitVolumes,
		KindDaemonSet:   OmitLabels | OmitAnnotations | OmitEnv | OmitCommand | OmitImage | OmitProbes | OmitVolumes,
		KindNode:        OmitLabels | OmitAnnotations | OmitMessages | OmitAddresses | OmitImage,
		KindNamespace:   OmitLabels | OmitAnnotations | OmitMessages,
	}
	for _, r := range allRecords(j) {
		if r.Omitted != want[r.Kind] {
			t.Fatalf("%v: %b want %b", r.Kind, r.Omitted, want[r.Kind])
		}
	}
}

func TestProjectedFacts(t *testing.T) {
	j := newTestJournal(t, 0)
	for _, o := range dirtyObjects() {
		if err := j.Upsert(o); err != nil {
			t.Fatal(err)
		}
	}
	got := map[Kind]Facts{}
	for _, r := range allRecords(j) {
		f := r.Facts
		f.Image = [8]byte{}
		got[r.Kind] = f
	}
	want := map[Kind]Facts{
		KindPod:         {Phase: PhaseRunning, Ready: ConditionTrue, Containers: 1, ReadyCount: 1, Restarts: 2},
		KindDeployment:  {Desired: 2},
		KindStatefulSet: {Desired: 2},
		KindDaemonSet:   {Desired: 0},
		KindNode:        {Ready: ConditionTrue, CPUMilli: 4000, MemoryBytes: 8 << 30},
		KindNamespace:   {Phase: PhaseActive},
	}
	for k, f := range want {
		if got[k] != f {
			t.Fatalf("%v: %+v want %+v", k, got[k], f)
		}
	}
}

func TestUnknownEnumsStayUnknown(t *testing.T) {
	const odd = "Hibernating-" + sentinel
	weird := []any{
		&corev1.Pod{ObjectMeta: dirtyMeta("p", "u1"), Status: corev1.PodStatus{Phase: odd, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: odd}}}},
		&corev1.Pod{ObjectMeta: dirtyMeta("q", "u2"), Status: corev1.PodStatus{Phase: corev1.PodUnknown, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionUnknown}}}},
		&appsv1.Deployment{ObjectMeta: dirtyMeta("d", "u3"), Spec: appsv1.DeploymentSpec{Strategy: appsv1.DeploymentStrategy{Type: odd}}},
		&appsv1.StatefulSet{ObjectMeta: dirtyMeta("s", "u4"), Spec: appsv1.StatefulSetSpec{UpdateStrategy: appsv1.StatefulSetUpdateStrategy{Type: odd}}},
		&corev1.Node{ObjectMeta: dirtyMeta("n", "u5"), Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: odd}, {Type: corev1.NodeDiskPressure, Status: odd}, {Type: odd, Status: corev1.ConditionTrue}}}},
		&corev1.Namespace{ObjectMeta: dirtyMeta("x", "u6"), Status: corev1.NamespaceStatus{Phase: odd}},
	}
	j := newTestJournal(t, 0)
	for _, o := range weird {
		if err := j.Upsert(o); err != nil {
			t.Fatal(err)
		}
	}
	r := allRecords(j)
	checks := []bool{
		r[0].Facts.Phase == PhaseUnrecognized && r[0].Facts.Ready == ConditionUnrecognized,
		r[1].Facts.Phase == PhaseReportedUnknown && r[1].Facts.Ready == ConditionReportedUnknown,
		r[2].Facts.Strategy == StrategyUnrecognized,
		r[3].Facts.Strategy == StrategyUnrecognized,
		r[4].Facts.Ready == ConditionUnrecognized && r[4].Facts.DiskPressure == ConditionUnrecognized && r[4].Facts.MemoryPressure == ConditionUnset,
		r[5].Facts.Phase == PhaseUnrecognized,
	}
	for i, ok := range checks {
		if !ok {
			t.Fatalf("%d: %+v", i, r[i].Facts)
		}
	}
	for _, s := range []fmt.Stringer{PhaseUnrecognized, ConditionUnrecognized, StrategyUnrecognized} {
		if s.String() != "valor desconhecido" {
			t.Fatal(s)
		}
	}
	if PhaseReportedUnknown.String() == PhaseUnrecognized.String() || ConditionReportedUnknown.String() == ConditionUnrecognized.String() {
		t.Fatal("a reported Unknown must differ from a value outside the enum")
	}
	if strings.Contains(exposed(t, j, nil), "Hibernating") {
		t.Fatal("raw enum text stored")
	}
}

func TestLargeInputIsNotCopied(t *testing.T) {
	big := &corev1.Pod{ObjectMeta: dirtyMeta("big", "uid-big")}
	for i := range 5000 {
		c := dirtyContainer()
		c.Image = fmt.Sprintf("img-%d", i)
		c.Env = append(c.Env, corev1.EnvVar{Name: "BLOB", Value: strings.Repeat("x", 4096)})
		big.Spec.Containers = append(big.Spec.Containers, c)
		big.Status.ContainerStatuses = append(big.Status.ContainerStatuses, corev1.ContainerStatus{RestartCount: 1})
	}
	var p projector
	got, err := p.project(big)
	if err != nil || got.facts.Containers != 5000 || got.facts.Restarts != -1 || got.facts.ReadyCount != -1 || got.omitted&OmitTruncated == 0 {
		t.Fatal(got, err)
	}
	small := &corev1.Pod{ObjectMeta: dirtyMeta("small", "uid-small"), Spec: corev1.PodSpec{Containers: big.Spec.Containers[:maxImages]}}
	bigAllocs := testing.AllocsPerRun(20, func() { _, _ = p.project(big) })
	smallAllocs := testing.AllocsPerRun(20, func() { _, _ = p.project(small) })
	if bigAllocs > smallAllocs+2 {
		t.Fatalf("projection allocations grow with input: %v vs %v", bigAllocs, smallAllocs)
	}
}

func TestImageIsAFingerprintWithASessionKey(t *testing.T) {
	a, b := newTestJournal(t, 0), newTestJournal(t, 0)
	pod := &corev1.Pod{ObjectMeta: dirtyMeta("p", "u"), Spec: dirtyPodSpec()}
	if err := a.Upsert(pod); err != nil {
		t.Fatal(err)
	}
	if err := b.Upsert(pod); err != nil {
		t.Fatal(err)
	}
	fa, fb := allRecords(a)[0].Facts.Image, allRecords(b)[0].Facts.Image
	if fa == [8]byte{} || fa == fb {
		t.Fatal("fingerprint must exist and depend on a per-journal key", fa, fb)
	}
	var plain projector
	for _, spec := range []corev1.PodSpec{{}, {Containers: []corev1.Container{{Name: "app"}}}} {
		empty, _ := plain.project(&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p", UID: "u"}, Spec: spec})
		if empty.facts.Image != [8]byte{} || empty.omitted&OmitImage != 0 {
			t.Fatal("no image, no fingerprint and nothing omitted", empty)
		}
	}
}

func TestIdentityValidation(t *testing.T) {
	var p projector
	for _, uid := range []string{"", "a b", "a\x00b", "a\u202eb", strings.Repeat("u", 129)} {
		if _, err := p.project(&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p", UID: types.UID(uid)}}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%q: %v", uid, err)
		}
	}
	for _, name := range []string{"", "a\x1b[31m", "a\u202eb", strings.Repeat("n", 254)} {
		got, err := p.project(&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, UID: "ok"}})
		if err != nil || got.name != "" {
			t.Fatalf("%q: %q %v", name, got.name, err)
		}
	}
	var nilPod *corev1.Pod
	if _, err := p.project(nilPod); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}
