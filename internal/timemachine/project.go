package timemachine

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"hash"
	"math"
	"reflect"
	"unicode"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

var (
	ErrForbidden   = errors.New("timemachine: tipo proibido no historico")
	ErrUnsupported = errors.New("timemachine: tipo sem projecao historica")
	ErrInvalid     = errors.New("timemachine: identidade invalida")
)

const (
	maxImages        = 64
	maxImageBytes    = 4096
	maxContainerName = 253
	maxContainers    = 256
	maxConditions    = 32
)

type projector struct {
	key     [32]byte
	mac     hash.Hash
	scratch [maxImageBytes]byte
	sum     [sha256.Size]byte
	scan    templateScan
}

func (p *projector) ready() {
	if p.mac == nil {
		p.mac = hmac.New(sha256.New, p.key[:])
	}
}

func (p *projector) project(obj any) (projection, error) {
	switch o := obj.(type) {
	case *corev1.Secret:
		return projection{}, ErrForbidden
	case *corev1.Pod:
		if o == nil {
			return projection{}, ErrInvalid
		}
		return p.pod(o)
	case *appsv1.Deployment:
		if o == nil {
			return projection{}, ErrInvalid
		}
		return p.deployment(o)
	case *appsv1.StatefulSet:
		if o == nil {
			return projection{}, ErrInvalid
		}
		return p.statefulSet(o)
	case *appsv1.DaemonSet:
		if o == nil {
			return projection{}, ErrInvalid
		}
		return p.daemonSet(o)
	case *corev1.Node:
		if o == nil {
			return projection{}, ErrInvalid
		}
		return p.node(o)
	case *corev1.Namespace:
		if o == nil {
			return projection{}, ErrInvalid
		}
		return p.namespace(o)
	case runtime.Object:
		if v := reflect.ValueOf(o); v.Kind() == reflect.Pointer && v.IsNil() {
			return projection{}, ErrInvalid
		}
		if o != nil {
			if gvk := o.GetObjectKind().GroupVersionKind(); gvk.Group == "" && gvk.Kind == "Secret" {
				return projection{}, ErrForbidden
			}
		}
	}
	return projection{}, ErrUnsupported
}

func identity(kind Kind, o metav1.Object) (projection, error) {
	uid := string(o.GetUID())
	if !safeToken(uid, 128) {
		return projection{}, ErrInvalid
	}
	out := projection{kind: kind, uid: uid}
	name, namespace := o.GetName(), o.GetNamespace()
	if safeToken(name, 253) && (namespace == "" || safeToken(namespace, 63)) {
		out.namespace, out.name = namespace, name
	}
	if len(o.GetLabels()) > 0 {
		out.omitted |= OmitLabels
	}
	if len(o.GetAnnotations()) > 0 {
		out.omitted |= OmitAnnotations
	}
	return out, nil
}

func safeToken(s string, limit int) bool {
	if s == "" || len(s) > limit {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.IsSpace(r) || r == unicode.ReplacementChar {
			return false
		}
	}
	return true
}

func (p *projector) pod(o *corev1.Pod) (projection, error) {
	out, err := identity(KindPod, o)
	if err != nil {
		return out, err
	}
	out.facts.Phase = podPhase(o.Status.Phase)
	for i, c := range o.Status.Conditions {
		if i == maxConditions {
			out.omitted |= OmitTruncated | OmitCutConditions
			break
		}
		if c.Type == corev1.PodReady {
			out.facts.Ready = condition(c.Status)
		}
		if c.Message != "" || c.Reason != "" {
			out.omitted |= OmitMessages
		}
	}
	out.facts.Containers = count(len(o.Spec.Containers))
	var restarts int64
	statuses := o.Status.ContainerStatuses
	for i := range statuses {
		if i == maxContainers {
			out.omitted |= OmitTruncated | OmitCutStatuses
			break
		}
		s := &statuses[i]
		if s.Ready {
			out.facts.ReadyCount++
		}
		restarts += int64(s.RestartCount)
		if s.State.Waiting != nil || s.State.Terminated != nil || s.LastTerminationState.Terminated != nil {
			out.omitted |= OmitMessages
		}
	}
	out.facts.Restarts = int32(min(max(restarts, 0), math.MaxInt32))
	if len(statuses) > maxContainers {
		out.facts.ReadyCount, out.facts.Restarts = -1, -1
	}
	if o.Status.Message != "" || o.Status.Reason != "" {
		out.omitted |= OmitMessages
	}
	if o.Status.PodIP != "" || o.Status.HostIP != "" || len(o.Status.PodIPs) > 0 {
		out.omitted |= OmitAddresses
	}
	if len(o.Spec.Volumes) > 0 {
		out.omitted |= OmitVolumes
	}
	out.facts.Image, out.omitted = p.template(o.Spec, out.omitted)
	return out, nil
}

type imageEntry struct {
	group uint8
	name  string
	image string
}

const (
	groupInit uint8 = iota + 1
	groupSidecar
	groupRegular
	groupEphemeral
)

type templateScan struct {
	entries [maxImages]imageEntry
	n       int
	scanned int
	omitted Omission
}

func (t *templateScan) visit(group uint8, name, image string, env, command, probes, mounts bool) bool {
	if t.scanned == maxContainers {
		t.omitted |= OmitTruncated | OmitCutImages
		return false
	}
	t.scanned++
	if env {
		t.omitted |= OmitEnv
	}
	if command {
		t.omitted |= OmitCommand
	}
	if probes {
		t.omitted |= OmitProbes
	}
	if mounts {
		t.omitted |= OmitVolumes
	}
	if image == "" {
		return true
	}
	t.omitted |= OmitImage
	if t.n == maxImages || len(image) > maxImageBytes || len(name) > maxContainerName {
		t.omitted |= OmitTruncated | OmitCutImages
		return true
	}
	t.entries[t.n] = imageEntry{group: group, name: name, image: image}
	t.n++
	return true
}

func (t *templateScan) container(group uint8, c *corev1.Container) bool {
	return t.visit(group, c.Name, c.Image, len(c.Env) > 0 || len(c.EnvFrom) > 0, len(c.Command) > 0 || len(c.Args) > 0,
		c.LivenessProbe != nil || c.ReadinessProbe != nil || c.StartupProbe != nil || c.Lifecycle != nil, len(c.VolumeMounts) > 0)
}

func entryLess(a, b imageEntry) bool {
	if a.name != b.name {
		return a.name < b.name
	}
	return a.image < b.image
}

func (p *projector) template(spec corev1.PodSpec, omitted Omission) ([8]byte, Omission) {
	p.scan = templateScan{omitted: omitted}
	t := &p.scan
	defer clear(t.entries[:])
	scan := func() {
		for i := range spec.InitContainers {
			c := &spec.InitContainers[i]
			group := groupInit
			if c.RestartPolicy != nil && *c.RestartPolicy == corev1.ContainerRestartPolicyAlways {
				group = groupSidecar
			}
			if !t.container(group, c) {
				return
			}
		}
		for i := range spec.Containers {
			if !t.container(groupRegular, &spec.Containers[i]) {
				return
			}
		}
		for i := range spec.EphemeralContainers {
			c := &spec.EphemeralContainers[i].EphemeralContainerCommon
			if !t.visit(groupEphemeral, c.Name, c.Image, len(c.Env) > 0 || len(c.EnvFrom) > 0, len(c.Command) > 0 || len(c.Args) > 0,
				c.LivenessProbe != nil || c.ReadinessProbe != nil || c.StartupProbe != nil || c.Lifecycle != nil, len(c.VolumeMounts) > 0) {
				return
			}
		}
	}
	scan()
	if len(spec.Volumes) > 0 {
		t.omitted |= OmitVolumes
	}
	var out [8]byte
	if t.n == 0 {
		return out, t.omitted
	}
	entries := t.entries[:t.n]
	for i := 1; i < len(entries); i++ {
		for k := i; k > 0 && entryLess(entries[k], entries[k-1]); k-- {
			entries[k], entries[k-1] = entries[k-1], entries[k]
		}
	}
	p.ready()
	p.mac.Reset()
	for _, e := range entries {
		p.scratch[0] = e.group
		p.mac.Write(p.scratch[:1])
		for _, text := range [2]string{e.name, e.image} {
			binary.BigEndian.PutUint64(p.scratch[:8], uint64(len(text)))
			p.mac.Write(p.scratch[:8])
			p.mac.Write(p.scratch[:copy(p.scratch[:], text)])
		}
	}
	copy(out[:], p.mac.Sum(p.sum[:0]))
	return out, t.omitted
}

func (p *projector) workload(kind Kind, o metav1.Object, replicas *int32, selector *metav1.LabelSelector, spec corev1.PodSpec, observed int64) (projection, error) {
	out, err := identity(kind, o)
	if err != nil {
		return out, err
	}
	out.facts.Desired = -1
	if replicas != nil {
		out.facts.Desired = *replicas
	}
	if selector != nil {
		out.omitted |= OmitSelector
	}
	out.facts.Settled = observed >= o.GetGeneration()
	out.facts.Image, out.omitted = p.template(spec, out.omitted)
	return out, nil
}

func (p *projector) deployment(o *appsv1.Deployment) (projection, error) {
	out, err := p.workload(KindDeployment, o, o.Spec.Replicas, o.Spec.Selector, o.Spec.Template.Spec, o.Status.ObservedGeneration)
	if err != nil {
		return out, err
	}
	out.facts.ReadyCount, out.facts.Available, out.facts.Updated = o.Status.ReadyReplicas, o.Status.AvailableReplicas, o.Status.UpdatedReplicas
	out.facts.Paused = o.Spec.Paused
	switch o.Spec.Strategy.Type {
	case "":
	case appsv1.RollingUpdateDeploymentStrategyType:
		out.facts.Strategy = StrategyRollingUpdate
	case appsv1.RecreateDeploymentStrategyType:
		out.facts.Strategy = StrategyRecreate
	default:
		out.facts.Strategy = StrategyUnrecognized
	}
	if len(o.Status.Conditions) > 0 {
		out.omitted |= OmitMessages
	}
	return out, nil
}

func (p *projector) statefulSet(o *appsv1.StatefulSet) (projection, error) {
	out, err := p.workload(KindStatefulSet, o, o.Spec.Replicas, o.Spec.Selector, o.Spec.Template.Spec, o.Status.ObservedGeneration)
	if err != nil {
		return out, err
	}
	out.facts.ReadyCount, out.facts.Available, out.facts.Updated = o.Status.ReadyReplicas, o.Status.AvailableReplicas, o.Status.UpdatedReplicas
	out.facts.Strategy = updateStrategy(string(o.Spec.UpdateStrategy.Type))
	if len(o.Status.Conditions) > 0 {
		out.omitted |= OmitMessages
	}
	return out, nil
}

func (p *projector) daemonSet(o *appsv1.DaemonSet) (projection, error) {
	desired := o.Status.DesiredNumberScheduled
	out, err := p.workload(KindDaemonSet, o, &desired, o.Spec.Selector, o.Spec.Template.Spec, o.Status.ObservedGeneration)
	if err != nil {
		return out, err
	}
	out.facts.ReadyCount, out.facts.Available, out.facts.Updated = o.Status.NumberReady, o.Status.NumberAvailable, o.Status.UpdatedNumberScheduled
	out.facts.Strategy = updateStrategy(string(o.Spec.UpdateStrategy.Type))
	if len(o.Status.Conditions) > 0 {
		out.omitted |= OmitMessages
	}
	return out, nil
}

func updateStrategy(s string) Strategy {
	switch s {
	case "":
		return StrategyUnset
	case "RollingUpdate":
		return StrategyRollingUpdate
	case "OnDelete":
		return StrategyOnDelete
	}
	return StrategyUnrecognized
}

func (p *projector) node(o *corev1.Node) (projection, error) {
	out, err := identity(KindNode, o)
	if err != nil {
		return out, err
	}
	out.facts.Unschedulable = o.Spec.Unschedulable
	for i, c := range o.Status.Conditions {
		if i == maxConditions {
			out.omitted |= OmitTruncated | OmitCutConditions
			break
		}
		if c.Message != "" || c.Reason != "" {
			out.omitted |= OmitMessages
		}
		switch c.Type {
		case corev1.NodeReady:
			out.facts.Ready = condition(c.Status)
		case corev1.NodeMemoryPressure:
			out.facts.MemoryPressure = condition(c.Status)
		case corev1.NodeDiskPressure:
			out.facts.DiskPressure = condition(c.Status)
		case corev1.NodePIDPressure:
			out.facts.PIDPressure = condition(c.Status)
		}
	}
	if cpu, ok := o.Status.Capacity[corev1.ResourceCPU]; ok {
		out.facts.CPUMilli = cpu.MilliValue()
	}
	if mem, ok := o.Status.Capacity[corev1.ResourceMemory]; ok {
		out.facts.MemoryBytes = mem.Value()
	}
	if len(o.Status.Addresses) > 0 {
		out.omitted |= OmitAddresses
	}
	if len(o.Status.Images) > 0 || o.Status.NodeInfo != (corev1.NodeSystemInfo{}) {
		out.omitted |= OmitImage
	}
	return out, nil
}

func (p *projector) namespace(o *corev1.Namespace) (projection, error) {
	out, err := identity(KindNamespace, o)
	if err != nil {
		return out, err
	}
	switch o.Status.Phase {
	case "":
	case corev1.NamespaceActive:
		out.facts.Phase = PhaseActive
	case corev1.NamespaceTerminating:
		out.facts.Phase = PhaseTerminating
	default:
		out.facts.Phase = PhaseUnrecognized
	}
	if len(o.Status.Conditions) > 0 {
		out.omitted |= OmitMessages
	}
	return out, nil
}

func podPhase(p corev1.PodPhase) Phase {
	switch p {
	case "":
		return PhaseUnset
	case corev1.PodPending:
		return PhasePending
	case corev1.PodRunning:
		return PhaseRunning
	case corev1.PodSucceeded:
		return PhaseSucceeded
	case corev1.PodFailed:
		return PhaseFailed
	case corev1.PodUnknown:
		return PhaseReportedUnknown
	}
	return PhaseUnrecognized
}

func condition(s corev1.ConditionStatus) Condition {
	switch s {
	case "":
		return ConditionUnset
	case corev1.ConditionTrue:
		return ConditionTrue
	case corev1.ConditionFalse:
		return ConditionFalse
	case corev1.ConditionUnknown:
		return ConditionReportedUnknown
	}
	return ConditionUnrecognized
}

func count(n int) int32 {
	return int32(min(max(n, 0), math.MaxInt32))
}
