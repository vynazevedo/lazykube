package appdiag

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/vynazevedo/lazykube/internal/netpath"
)

const (
	podPending  = "Pending"
	podEvicted  = "Evicted"
	condTrue    = "True"
	condFalse   = "False"
	typeWarning = "Warning"
)

var brokenPodReasons = []string{"CrashLoopBackOff", "ImagePullBackOff", "ErrImagePull", "CreateContainerConfigError", podEvicted}

var metricReasons = []string{
	"FailedGetResourceMetric",
	"FailedGetContainerResourceMetric",
	"FailedGetPodsMetric",
	"FailedGetObjectMetric",
	"FailedGetExternalMetric",
	"InvalidMetricSourceType",
	"FailedComputeMetricsReplicas",
}

func (l *Link) set(st State, name, text string) {
	l.setTail(st, name, text, "")
}

func (l *Link) setTail(st State, name, head, tail string) {
	l.State, l.Rule, l.head, l.tail = st, rule(name), clip(clean(head), MaxText), clean(tail)
	l.Text = safe(head)
	if l.tail != "" {
		l.Text = withTail(head, tail)
	}
}

func (l *Link) cite(e Evidence) {
	l.Evidence = append(l.Evidence, e)
}

func podEvidence(p Pod, name, text string) Evidence {
	return Evidence{Kind: string(KindPod), Namespace: safe(p.Namespace), Name: safe(p.Name), UID: safe(p.UID), ResourceVersion: safe(p.ResourceVersion), Source: "pod", At: p.ObservedSince, Rule: rule(name), Text: safe(text)}
}

func eventEvidence(e Event, name string) Evidence {
	count := "count não lido"
	if e.Count > 0 {
		count = fmt.Sprintf("count %d", e.Count)
	}
	text := fmt.Sprintf("%s %s: %s (%s, série; primeiro %s, último %s)", e.Type, e.Reason, e.Message, count, clock(e.First), clock(e.Last))
	return Evidence{Kind: "Event", UID: safe(e.UID), Source: safe("evento sobre " + e.InvolvedKind + " " + e.InvolvedUID), At: e.Last, Rule: rule(name), Text: safe(text)}
}

func controllerEvidence(c *Controller, name, text string) Evidence {
	return Evidence{Kind: safe(string(c.Kind)), Namespace: safe(c.Namespace), Name: safe(c.Name), UID: safe(c.UID), ResourceVersion: safe(c.ResourceVersion), Source: "controlador", Rule: rule(name), Text: safe(text)}
}

func warnings(f facts, uid, reason string) []Event {
	var out []Event
	for _, e := range f.events {
		if e.Type == typeWarning && e.Reason == reason && e.InvolvedUID == uid {
			out = append(out, e)
		}
	}
	return out
}

func containerOf(fieldPath string) string {
	for _, prefix := range []string{"spec.containers{", "spec.initContainers{", "spec.ephemeralContainers{"} {
		if rest, ok := strings.CutPrefix(fieldPath, prefix); ok {
			if name, ok := strings.CutSuffix(rest, "}"); ok {
				return name
			}
		}
	}
	return ""
}

func findContainer(p Pod, name string) *Container {
	for i := range p.Containers {
		if p.Containers[i].Name == name {
			return &p.Containers[i]
		}
	}
	return nil
}

func condition(cs []Condition, kind, status string, reasons ...string) *Condition {
	for i := range cs {
		if cs[i].Type == kind && cs[i].Status == status && (len(reasons) == 0 || slices.Contains(reasons, cs[i].Reason)) {
			return &cs[i]
		}
	}
	return nil
}

func podID(p Pod) string {
	if p.UID != "" {
		return p.UID
	}
	return p.Namespace + "/" + p.Name
}

type podSet map[string]bool

func (s podSet) add(p Pod) {
	s[podID(p)] = true
}

func distinct(ps []Pod) int {
	s := podSet{}
	for _, p := range ps {
		s.add(p)
	}
	return len(s)
}

func done(p Pod) bool {
	return p.Phase == "Succeeded"
}

func admission(f facts) Link {
	l := Link{ID: LinkAdmission, Coverage: f.evCover}
	if f.in.Target.Kind == KindPod {
		l.set(StateNotApplicable, "admissao", "Recursos: o pod já foi criado.")
		return l
	}
	var quota, limit []Event
	for _, e := range f.events {
		if e.Type != typeWarning || e.Reason != "FailedCreate" || !f.owners[e.InvolvedUID] {
			continue
		}
		switch {
		case quotaName(e.Message) != "":
			quota = append(quota, e)
		case limitRejection(e.Message):
			limit = append(limit, e)
		}
	}
	refused := map[string]bool{}
	for _, e := range quota {
		l.cite(eventEvidence(e, "quota-recusa"))
		refused[quotaName(e.Message)] = true
	}
	for _, q := range f.in.Quotas {
		if refused[q.Name] {
			l.cite(Evidence{Kind: "ResourceQuota", Name: safe(q.Name), UID: safe(q.UID), Source: "quota, contexto atual", Rule: rule("quota-recusa"), Text: safe(quotaText(q))})
		}
	}
	for _, e := range limit {
		l.cite(eventEvidence(e, "limitrange-recusa"))
	}
	switch {
	case len(quota) > 0:
		l.setTail(StateBroken, "quota-recusa", "Criação recusada por quota segundo evento: "+quotaName(quota[0].Message), ".")
	case len(limit) > 0:
		l.set(StateBroken, "limitrange-recusa", "Criação recusada por restrição de recursos segundo evento.")
	default:
		if qs := atLimit(f.in.Quotas); len(qs) > 0 && f.in.QuotaSource.Coverage == CoverageComplete {
			l.setTail(StateAttention, "quota-limite", "Quota no limite observado: "+qs[0].Name, "; nenhuma recusa confirmada.")
			for _, q := range qs {
				l.cite(Evidence{Kind: "ResourceQuota", Name: safe(q.Name), UID: safe(q.UID), Source: "quota", Rule: rule("quota-limite"), Text: safe(quotaText(q))})
			}
			break
		}
		if len(f.in.Limits) > 0 {
			l.set(StateReady, "limitrange-sem-recusa", "Recursos: sem recusa confirmada; LimitRange observado, impacto na falha não confirmado.")
			break
		}
		l.set(StateReady, "admissao", "Recursos: sem recusa confirmada nos eventos lidos.")
	}
	return settle(l, "Recursos")
}

func quotaName(msg string) string {
	_, rest, ok := strings.Cut(msg, "exceeded quota: ")
	if !ok {
		return ""
	}
	name, _, _ := strings.Cut(rest, ",")
	return safe(strings.TrimSpace(name))
}

func limitRejection(msg string) bool {
	if !strings.Contains(msg, "forbidden") {
		return false
	}
	for _, mark := range []string{"usage per Container is", "usage per Pod is", "LimitRange", "limit to request ratio"} {
		if strings.Contains(msg, mark) {
			return true
		}
	}
	return false
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func atLimit(qs []Quota) []Quota {
	var out []Quota
	for _, q := range qs {
		for _, k := range sortedKeys(q.Hard) {
			if used, ok := q.Used[k]; ok && used == q.Hard[k] {
				out = append(out, q)
				break
			}
		}
	}
	return out
}

func quotaText(q Quota) string {
	var parts []string
	for _, k := range sortedKeys(q.Hard) {
		used, ok := q.Used[k]
		if !ok {
			used = "?"
		}
		parts = append(parts, k+" "+used+"/"+q.Hard[k])
	}
	return "usado/limite: " + strings.Join(parts, ", ")
}

func scheduling(f facts) Link {
	l := Link{ID: LinkScheduling, Coverage: f.podCover, Observed: N(int64(distinct(f.pods)))}
	if len(f.pods) == 0 {
		l.set(StateNotApplicable, "agendamento", "Agendamento: nenhum pod relacionado observado.")
		if f.podCover != CoverageComplete {
			l.set(StateUnknown, "agendamento", "Agendamento: indeterminado, pods com cobertura "+f.podCover.String()+".")
		}
		return l
	}
	var pending []Pod
	unread := podSet{}
	for _, p := range f.pods {
		switch {
		case p.Scheduled == condFalse:
			pending = append(pending, p)
		case p.Scheduled != condTrue && !done(p) && p.Phase != "Failed":
			unread.add(p)
		}
	}
	if len(pending) == 0 {
		if len(unread) > 0 {
			l.set(StateUnknown, "agendamento", fmt.Sprintf("Agendamento: condição PodScheduled não lida em %d pods.", len(unread)))
			return l
		}
		l.set(StateReady, "agendamento", "Agendamento: pronto nos dados lidos.")
		return settle(l, "Agendamento")
	}
	l.Affected = N(int64(distinct(pending)))
	var resources, other []Event
	for _, p := range pending {
		l.cite(podEvidence(p, "agendamento", "PodScheduled=False"))
		evs := warnings(f, p.UID, "FailedScheduling")
		if len(evs) == 0 {
			continue
		}
		e := evs[0]
		if strings.Contains(e.Message, "Insufficient cpu") || strings.Contains(e.Message, "Insufficient memory") {
			resources = append(resources, e)
		} else {
			other = append(other, e)
		}
		for _, ev := range evs {
			l.cite(eventEvidence(ev, "agendamento"))
		}
	}
	switch {
	case len(resources) > 0:
		l.set(StateBroken, "agendamento-recursos", "Agendamento recusado por recursos insuficientes segundo evento.")
	case len(other) > 0:
		l.setTail(StateBroken, "agendamento-motivo", "Agendamento: "+strings.TrimSuffix(clean(other[0].Message), "."), "; elegibilidade completa não avaliada.")
	default:
		l.Coverage = worst(l.Coverage, f.evCover)
		l.set(StateAttention, "agendamento", fmt.Sprintf("Agendamento: %d/%d pods sem agendamento; motivo não observado nos eventos lidos.", distinct(pending), distinct(f.pods)))
	}
	return l
}

type motive struct {
	reason    string
	container string
}

func (m motive) text() string {
	if m.container == "" {
		return m.reason
	}
	return m.reason + " (container " + m.container + ")"
}

func podMotives(p Pod) []motive {
	var out []motive
	if p.Phase == "Failed" && p.Reason == podEvicted {
		out = append(out, motive{reason: podEvicted})
	}
	for _, c := range p.Containers {
		if slices.Contains(brokenPodReasons, c.WaitingReason) {
			out = append(out, motive{reason: c.WaitingReason, container: c.Name})
		}
	}
	if len(out) == 0 && p.Phase == podPending {
		out = append(out, motive{reason: podPending})
	}
	return out
}

type exit struct {
	summary  string
	evidence string
	oom      bool
}

func terminations(p Pod) []exit {
	var out []exit
	for _, c := range p.Containers {
		t := c.LastTerminated
		if t == nil {
			continue
		}
		if t.Reason == "OOMKilled" && !t.FinishedAt.IsZero() {
			text := fmt.Sprintf("Container %s: OOMKilled às %s; exit code %d.", c.Name, clock(t.FinishedAt), t.ExitCode)
			out = append(out, exit{summary: text, evidence: text, oom: true})
			continue
		}
		if t.ExitCode != 0 {
			text := fmt.Sprintf("Encerramento %d; causa não confirmada.", t.ExitCode)
			out = append(out, exit{summary: text, evidence: "Container " + c.Name + ": " + text})
		}
	}
	return out
}

func citeMotives(l *Link, pods []Pod, motives [][]motive, keep func(motive) bool) {
	for i, p := range pods {
		for _, m := range motives[i] {
			if keep(m) {
				l.cite(podEvidence(p, "pods-motivo", m.text()))
			}
		}
	}
}

func (f facts) desired() Count {
	if f.ctl == nil {
		return Count{}
	}
	return f.ctl.Desired
}

func podsLink(f facts) Link {
	l := Link{ID: LinkPods, Coverage: f.podCover, Observed: N(int64(distinct(f.pods))), Expected: f.desired()}
	if len(f.pods) == 0 {
		return emptyPods(f, l)
	}
	counts := map[string][]Pod{}
	motives := make([][]motive, len(f.pods))
	for i, p := range f.pods {
		for _, m := range podMotives(p) {
			motives[i] = append(motives[i], m)
			counts[m.reason] = append(counts[m.reason], p)
		}
	}
	chosen := ""
	for _, r := range brokenPodReasons {
		if distinct(counts[r]) > distinct(counts[chosen]) {
			chosen = r
		}
	}
	if chosen == "" && len(counts[podPending]) > 0 {
		chosen = podPending
	}
	var since time.Time
	for _, p := range counts[chosen] {
		if !p.ObservedSince.IsZero() && (since.IsZero() || p.ObservedSince.Before(since)) {
			since = p.ObservedSince
		}
	}
	citeMotives(&l, f.pods, motives, func(m motive) bool { return m.reason == chosen })
	citeMotives(&l, f.pods, motives, func(m motive) bool { return m.reason != chosen })
	var lastExit string
	oom := false
	for _, p := range f.pods {
		for _, e := range terminations(p) {
			l.cite(podEvidence(p, "encerramento", e.evidence))
			if lastExit == "" || e.oom && !oom {
				lastExit, oom = e.summary, oom || e.oom
			}
		}
	}
	notReady, unread, running := podSet{}, podSet{}, podSet{}
	for _, p := range f.pods {
		if done(p) {
			continue
		}
		running.add(p)
		if f.mixed[podID(p)] {
			continue
		}
		switch p.Ready {
		case condTrue:
		case condFalse:
			notReady.add(p)
			l.cite(podEvidence(p, "pods-ready", "Ready=False observado"))
		default:
			unread.add(p)
		}
	}
	if chosen != "" {
		affected := distinct(counts[chosen])
		l.Affected = N(int64(affected))
		st := StateBroken
		if chosen == podPending {
			st = StateAttention
		}
		l.set(st, "pods-motivo", fmt.Sprintf("Pods: %d/%d com %s; observado desde %s.", affected, distinct(f.pods), chosen, clock(since)))
		return l
	}
	if lastExit != "" {
		l.set(StateAttention, "encerramento", lastExit)
		return l
	}
	switch {
	case len(notReady) > 0:
		l.Affected = N(int64(len(notReady)))
		l.set(StateAttention, "pods-ready", fmt.Sprintf("Pods: %d/%d não Ready.", len(notReady), len(running)))
		return l
	case len(f.mixed) > 0:
		l.set(StateUnknown, "pods-ready", fmt.Sprintf("Pods: condição Ready conflitante entre cópias em %d pods.", len(f.mixed)))
		return l
	case len(unread) > 0:
		l.set(StateUnknown, "pods-ready", fmt.Sprintf("Pods: condição Ready não lida em %d pods.", len(unread)))
		return l
	case len(running) == 0:
		l.set(StateReady, "pods-concluidos", "Pods: execução concluída.")
	default:
		l.set(StateReady, "pods-ready", fmt.Sprintf("Pods: %d/%d Ready.", len(running), len(running)))
	}
	return settle(l, "Pods")
}

func emptyPods(f facts, l Link) Link {
	d := f.desired()
	switch {
	case f.podCover != CoverageComplete:
		l.set(StateUnknown, "pods-vazio", "Pods: indeterminado, cobertura "+f.podCover.String()+".")
	case f.in.Target.Kind == KindJob || f.in.Target.Kind == KindCronJob:
		l.set(StateNotApplicable, "pods-vazio", "Pods: nenhuma execução ativa observada.")
	case d.Known && d.Value == 0:
		l.set(StateNotApplicable, "pods-vazio", "Pods: 0 réplicas desejadas.")
	case d.Known:
		l.set(StateAttention, "pods-vazio", fmt.Sprintf("Pods: 0/%d observados.", d.Value))
	default:
		l.set(StateUnknown, "pods-vazio", "Pods: nenhum pod relacionado observado; réplicas desejadas não lidas.")
	}
	return l
}

type probeHit struct {
	pod   Pod
	event Event
	ct    *Container
}

func probeKind(msg string, ct *Container) string {
	switch {
	case ct == nil:
		return ""
	case strings.HasPrefix(msg, "Readiness probe") && ct.Readiness:
		return "readiness"
	case strings.HasPrefix(msg, "Liveness probe") && ct.Liveness:
		return "liveness"
	case strings.HasPrefix(msg, "Startup probe") && ct.Startup:
		return "startup"
	}
	return ""
}

func probes(f facts) Link {
	l := Link{ID: LinkProbes, Coverage: worst(f.podCover, f.evCover), Observed: N(int64(distinct(f.pods)))}
	if len(f.pods) == 0 {
		l.set(StateNotApplicable, "probes", "Probes: nenhum pod relacionado observado.")
		if l.Coverage != CoverageComplete {
			l.set(StateUnknown, "probes", "Probes: indeterminado, cobertura "+l.Coverage.String()+".")
		}
		return l
	}
	hits := map[string][]probeHit{}
	ready, notReady := podSet{}, podSet{}
	for _, p := range f.pods {
		switch {
		case f.mixed[podID(p)]:
		case p.Ready == condTrue:
			ready.add(p)
		case p.Ready == condFalse && !done(p):
			notReady.add(p)
		}
		seen := map[string]bool{}
		for _, e := range warnings(f, p.UID, "Unhealthy") {
			ct := findContainer(p, containerOf(e.FieldPath))
			kind := probeKind(e.Message, ct)
			key := kind + "/" + containerOf(e.FieldPath)
			if seen[key] {
				continue
			}
			seen[key] = true
			hits[kind] = append(hits[kind], probeHit{pod: p, event: e, ct: ct})
		}
	}
	for _, kind := range []string{"readiness", "liveness", "startup", ""} {
		for _, h := range hits[kind] {
			l.cite(eventEvidence(h.event, "probes-"+cmpKind(kind)))
		}
	}
	if r := hits["readiness"]; len(r) > 0 {
		affected, active := podSet{}, podSet{}
		for _, h := range r {
			affected.add(h.pod)
			if h.pod.Ready == condFalse {
				active.add(h.pod)
			}
		}
		l.Affected = N(int64(len(affected)))
		st := StateAttention
		if len(active) > 0 {
			st = StateBroken
		}
		l.set(st, "probes-readiness", fmt.Sprintf("Readiness falhou segundo evento em %d pods; prontidão atual %d/%d Ready%s.", len(affected), len(ready), distinct(f.pods), mixedSuffix(f)))
		return l
	}
	if lv := append(slices.Clone(hits["liveness"]), hits["startup"]...); len(lv) > 0 {
		l.Affected = N(int64(hitPods(lv)))
		l.set(StateAttention, "probes-liveness", "Liveness/startup: falha reportada; "+restartDelta(lv)+" Relação causal não confirmada.")
		return l
	}
	if len(hits[""]) > 0 {
		l.Affected = N(int64(hitPods(hits[""])))
		l.set(StateAttention, "probes-generica", "Probes: falha reportada, probe não identificada.")
		return l
	}
	if len(notReady) > 0 {
		l.set(StateUnknown, "probes-sem-evento", fmt.Sprintf("Probes: %d pods não Ready sem evento que identifique probe; probe não confirmada.", len(notReady)))
		return l
	}
	l.set(StateReady, "probes", "Probes: nenhuma falha reportada nos eventos lidos.")
	return settle(l, "Probes")
}

func mixedSuffix(f facts) string {
	if len(f.mixed) == 0 {
		return ""
	}
	return fmt.Sprintf(", %d com Ready conflitante entre cópias", len(f.mixed))
}

func hitPods(hs []probeHit) int {
	s := podSet{}
	for _, h := range hs {
		s.add(h.pod)
	}
	return len(s)
}

func cmpKind(kind string) string {
	if kind == "" {
		return "generica"
	}
	return kind
}

func restartDelta(hits []probeHit) string {
	total := int64(0)
	seen := map[string]bool{}
	for _, h := range hits {
		key := h.pod.UID + "/" + h.ct.Name
		if seen[key] {
			continue
		}
		seen[key] = true
		if !h.ct.RestartsAtStart.Known {
			return "reinícios na janela não observados."
		}
		total += max(h.ct.Restarts-h.ct.RestartsAtStart.Value, 0)
	}
	return fmt.Sprintf("%d reinícios observados na janela.", total)
}

func rollout(f facts) Link {
	t := f.in.Target
	l := Link{ID: LinkRollout, Coverage: f.in.ControllerSource.Coverage}
	if t.Kind == KindPod {
		l.set(StateNotApplicable, "rollout", "Rollout: não aplicável a um pod isolado.")
		return l
	}
	if f.ctl == nil {
		l.set(StateUnknown, "rollout", "Rollout: "+f.ctlStale+".")
		return l
	}
	c := f.ctl
	l.Expected = c.Desired
	if c.Generation < 0 || c.ObservedGeneration < 0 || c.ObservedGeneration < c.Generation {
		for _, cond := range c.Conditions {
			if cond.Type == "Failed" && cond.Status == condTrue || cond.Type == "Progressing" && cond.Status == condFalse {
				l.cite(controllerEvidence(c, "rollout-geracao", cond.Type+"="+cond.Status+" "+cond.Reason+": "+cond.Message+"; geração atual ainda não observada"))
			}
		}
		l.set(StateUnknown, "rollout-geracao", fmt.Sprintf("Rollout: controlador ainda não observou a geração %d (observada %d).", c.Generation, c.ObservedGeneration))
		return l
	}
	switch t.Kind {
	case KindDeployment:
		l.Coverage = worst(l.Coverage, f.in.ReplicaSetSource.Coverage)
		deployment(f, &l)
	case KindStatefulSet, KindDaemonSet:
		ordered(c, &l)
	case KindJob:
		job(c, &l)
	case KindCronJob:
		l.Coverage = worst(l.Coverage, f.in.JobSource.Coverage)
		cronJob(f, &l)
	default:
		l.set(StateUnknown, "rollout", "Rollout: tipo "+safe(string(t.Kind))+" sem regra de diagnóstico.")
		return l
	}
	return settle(l, "Rollout")
}

func deployment(f facts, l *Link) {
	c := f.ctl
	imageChange(f, l)
	newRS := attentionReplicaSets(f)
	for _, rs := range newRS {
		l.cite(Evidence{Kind: "ReplicaSet", Namespace: safe(rs.Namespace), Name: safe(rs.Name), UID: safe(rs.UID), Source: safe("replicaset da revisão " + rs.Revision), Rule: rule("rollout-replicaset"), Text: safe(fmt.Sprintf("0/%d prontas", rs.Replicas.Value))})
	}
	if p := condition(c.Conditions, "Progressing", condFalse, "ProgressDeadlineExceeded"); p != nil {
		l.cite(controllerEvidence(c, "rollout-prazo", "Progressing=False/ProgressDeadlineExceeded: "+p.Message))
		l.set(StateBroken, "rollout-prazo", fmt.Sprintf("Rollout: prazo de progresso excedido segundo o controlador; %s/%s disponíveis.", c.Available, c.Desired))
		return
	}
	if c.Paused {
		l.set(StateAttention, "rollout-pausado", fmt.Sprintf("Rollout pausado; %s/%s disponíveis.", c.Available, c.Desired))
		return
	}
	if c.Desired.Known && c.Desired.Value == 0 {
		l.set(StateReady, "rollout", "Rollout: 0 réplicas desejadas.")
		return
	}
	if len(newRS) > 0 {
		l.set(StateAttention, "rollout-replicaset", fmt.Sprintf("Atenção: novo ReplicaSet com 0/%d réplicas prontas; veja pods e eventos.", newRS[0].Replicas.Value))
		return
	}
	if behind(c.Updated, c.Desired) || behind(c.Available, c.Desired) {
		l.set(StateAttention, "rollout-andamento", fmt.Sprintf("Rollout em andamento: %s/%s atualizadas, %s/%s disponíveis.", c.Updated, c.Desired, c.Available, c.Desired))
		return
	}
	if !c.Available.Known || !c.Desired.Known || !c.Updated.Known {
		l.set(StateUnknown, "rollout", "Rollout: contadores de réplicas não lidos.")
		return
	}
	l.set(StateReady, "rollout", fmt.Sprintf("Rollout: %s/%s disponíveis na geração observada.", c.Available, c.Desired))
}

func attentionReplicaSets(f facts) []ReplicaSet {
	c := f.ctl
	if f.in.ReplicaSetSource.Coverage != CoverageComplete || c.Revision == "" {
		return nil
	}
	var out []ReplicaSet
	for _, rs := range f.in.ReplicaSets {
		if rs.OwnerUID == c.UID && rs.Namespace == c.Namespace && rs.Revision == c.Revision && rs.Replicas.Known && rs.Replicas.Value > 0 && rs.Ready.Known && rs.Ready.Value == 0 {
			out = append(out, rs)
		}
	}
	return out
}

func generationBehind(gen, observed int64) bool {
	return gen < 0 || observed < 0 || gen > 0 && observed < gen
}

func behind(have, want Count) bool {
	return have.Known && want.Known && have.Value < want.Value
}

func imageChange(f facts, l *Link) {
	prev := f.in.Previous
	if prev == nil || prev.UID != f.ctl.UID || prev.Namespace != f.ctl.Namespace {
		l.cite(controllerEvidence(f.ctl, "mudanca-imagem", "Mudança de imagem: snapshot anterior não observado nesta sessão."))
		return
	}
	before := map[string]string{}
	for _, im := range prev.Images {
		before[im.Container] = im.Image
	}
	for _, im := range f.ctl.Images {
		if old, ok := before[im.Container]; ok && old != im.Image {
			l.cite(controllerEvidence(f.ctl, "mudanca-imagem", withTail(fmt.Sprintf("Mudança observada: %s %s -> %s", im.Container, old, im.Image), "; associação temporal, não causa confirmada.")))
		}
	}
}

func ordered(c *Controller, l *Link) {
	strategy := safe(c.Strategy)
	if strategy == "" {
		strategy = "não informada"
	}
	if c.Partition.Known && c.Partition.Value > 0 {
		strategy += fmt.Sprintf(" partition %d", c.Partition.Value)
	}
	if c.Desired.Known && c.Desired.Value == 0 {
		l.set(StateReady, "atualizacao", "Rollout: 0 réplicas desejadas.")
		return
	}
	revisions := c.UpdateRevision != "" && c.CurrentRevision != "" && c.UpdateRevision != c.CurrentRevision
	if behind(c.Ready, c.Desired) || behind(c.Updated, c.Desired) || revisions {
		if revisions {
			l.cite(controllerEvidence(c, "atualizacao", "currentRevision "+c.CurrentRevision+", updateRevision "+c.UpdateRevision))
		}
		l.set(StateAttention, "atualizacao", fmt.Sprintf("Atualização incompleta: %s/%s prontas; estratégia %s.", c.Ready, c.Desired, strategy))
		return
	}
	if !c.Ready.Known || !c.Desired.Known || !c.Updated.Known {
		l.set(StateUnknown, "atualizacao", "Rollout: contadores de réplicas não lidos.")
		return
	}
	l.set(StateReady, "atualizacao", fmt.Sprintf("Rollout: %s/%s prontas; estratégia %s.", c.Ready, c.Desired, strategy))
}

func citeFailures(j *Controller, l *Link, rule, prefix string) {
	for _, c := range j.Conditions {
		if c.Type == "Failed" && c.Status == condTrue {
			l.cite(controllerEvidence(j, rule, prefix+"Failed=True "+c.Reason+": "+c.Message))
		}
	}
}

func job(c *Controller, l *Link) {
	if fc := condition(c.Conditions, "Failed", condTrue); fc != nil {
		citeFailures(c, l, "job-falhou", "")
		l.setTail(StateBroken, "job-falhou", "Job falhou: "+fc.Reason, "observado.")
		return
	}
	if cc := condition(c.Conditions, "Complete", condTrue); cc != nil {
		l.set(StateReady, "job-concluido", "Job concluído segundo o controlador.")
		return
	}
	if !c.Active.Known || c.Active.Value <= 0 {
		l.set(StateUnknown, "job-execucao", "Job sem condição final e sem execução ativa observada.")
		return
	}
	l.set(StateReady, "job-execucao", fmt.Sprintf("Job em execução: %d ativos, sem condição final.", c.Active.Value))
}

func ownedJobs(f facts) []*Controller {
	var out []*Controller
	for i := range f.in.Jobs {
		j := &f.in.Jobs[i]
		if j.Kind == KindJob && j.OwnerUID == f.ctl.UID && j.Namespace == f.ctl.Namespace {
			out = append(out, j)
		}
	}
	return out
}

func failed(j *Controller) *Condition {
	return condition(j.Conditions, "Failed", condTrue)
}

func jobTime(j *Controller) (latest time.Time) {
	for _, c := range j.Conditions {
		if c.At.After(latest) {
			latest = c.At
		}
	}
	return latest
}

func cronJob(f facts, l *Link) {
	jobs := ownedJobs(f)
	var latest time.Time
	for _, j := range jobs {
		if t := jobTime(j); t.After(latest) {
			latest = t
		}
	}
	var tied, broken []*Controller
	for _, j := range jobs {
		switch {
		case jobTime(j).Equal(latest):
			tied = append(tied, j)
			if failed(j) != nil {
				broken = append(broken, j)
			}
		case failed(j) != nil:
			citeFailures(j, l, "job-falha-anterior", "falha anterior à execução mais recente: ")
		}
	}
	if len(broken) > 0 {
		for _, j := range tied {
			if failed(j) != nil {
				citeFailures(j, l, "job-falhou", "")
			} else {
				l.cite(controllerEvidence(j, "job-empate", "sem falha, mesmo horário de condição "+clock(latest)))
			}
		}
		tail := "observado."
		if n := distinctBy(tied, func(j *Controller) string { return identity(j.UID, j.Namespace, j.Name) }); n > 1 {
			tail = fmt.Sprintf("observado; %d Jobs com o mesmo horário de condição, ordem entre eles não determinada.", n)
		}
		l.setTail(StateBroken, "job-falhou", "Job falhou: "+failed(broken[0]).Reason, tail)
		return
	}
	if f.ctl.Suspend {
		l.set(StateAttention, "cronjob-suspenso", "CronJob suspenso; novas execuções agendadas suspensas.")
		return
	}
	l.set(StateReady, "cronjob", "CronJob: última execução sem falha observada; último agendamento "+clock(f.ctl.LastSchedule)+".")
}

func routeState(s netpath.Status) State {
	switch s {
	case netpath.StatusOK:
		return StateReady
	case netpath.StatusAttention:
		return StateAttention
	case netpath.StatusDraining:
		return StateDraining
	case netpath.StatusBroken:
		return StateBroken
	}
	return StateUnknown
}

func networkVerdict(r netpath.Route) (string, string) {
	v := r.Verdict()
	if head, ok := strings.CutSuffix(v, "; o tráfego não foi testado"); ok {
		return "Rede: " + head, "; o tráfego não foi testado."
	}
	return "Rede: " + v, ". Tráfego não testado."
}

func routeKey(r netpath.Route) string {
	var b strings.Builder
	for _, st := range r.Steps {
		fmt.Fprintf(&b, "%q %d %q;", st.Kind, st.Status, st.Evidence)
	}
	return b.String()
}

func firstStep(r netpath.Route) int {
	for _, want := range []netpath.Status{netpath.StatusBroken, netpath.StatusDraining, netpath.StatusAttention, netpath.StatusUnknown} {
		for i, st := range r.Steps {
			if st.Status == want {
				return i
			}
		}
	}
	return -1
}

func routeVerdict(r netpath.Route, cov Coverage) RouteVerdict {
	head, tail := networkVerdict(r)
	rv := RouteVerdict{Title: safe(r.Title), State: StateReady, Coverage: cov, Verdict: withTail(head, tail), head: head, tail: tail}
	first := firstStep(r)
	if first >= 0 {
		rv.State = routeState(r.Steps[first].Status)
	}
	for i, st := range r.Steps {
		if i != first && st.Status == netpath.StatusUnknown {
			rv.Gaps = append(rv.Gaps, safe(string(st.Kind)+": "+st.Evidence))
		}
	}
	if len(rv.Gaps) > 0 {
		rv.Coverage = worst(rv.Coverage, CoveragePartial)
	}
	if rv.State == StateReady && rv.Coverage != CoverageComplete {
		rv.State = StateUnknown
		rv.Verdict = "Rede: indeterminado, cobertura " + rv.Coverage.String() + "."
		rv.head, rv.tail = rv.Verdict, ""
	}
	return rv
}

func networkLink(f facts) (Link, []RouteVerdict, bool) {
	l := Link{ID: LinkNetwork, Coverage: f.in.NetworkSource.Coverage}
	jobLike := f.in.Target.Kind == KindJob || f.in.Target.Kind == KindCronJob
	if f.in.Network == nil {
		if jobLike {
			l.set(StateNotApplicable, "rede", "Rede: não aplicável a Job sem rota observada.")
			return l, nil, false
		}
		l.set(StateUnknown, "rede", "Rede: indeterminado, painel não carregado.")
		return l, nil, false
	}
	routes := slices.Clone(f.in.Network.Routes)
	slices.SortFunc(routes, func(a, b netpath.Route) int {
		return cmp.Or(strings.Compare(a.Title, b.Title), strings.Compare(routeKey(a), routeKey(b)))
	})
	routes = compact(routes, func(r netpath.Route) string { return r.Title })
	conflicting := conflictingTitles(routes)
	cut := len(routes) > MaxRoutes
	if cut {
		routes = routes[:MaxRoutes]
	}
	if cut || f.in.Network.Truncated {
		l.Coverage = worst(l.Coverage, CoveragePartial)
	}
	source := l.Coverage
	out := make([]RouteVerdict, 0, len(routes))
	for _, r := range routes {
		rv := routeVerdict(r, source)
		if conflicting[r.Title] {
			rv.Gaps = append(rv.Gaps, "cópias conflitantes da mesma rota")
			rv.Coverage = worst(rv.Coverage, CoveragePartial)
			if rv.State == StateReady {
				rv.State, rv.Verdict = StateUnknown, "Rede: rota com cópias conflitantes; indeterminado."
				rv.head, rv.tail = rv.Verdict, ""
			}
		}
		for _, g := range rv.Gaps {
			l.cite(Evidence{Kind: "Rota", Name: rv.Title, Source: "netpath", Rule: rule("rede-lacuna"), Text: safe("lacuna anterior ou paralela: " + g)})
		}
		l.Coverage = worst(l.Coverage, rv.Coverage)
		out = append(out, rv)
	}
	l.Observed = N(int64(len(out)))
	switch len(out) {
	case 0:
		l.set(StateNotApplicable, "rede", "Rede: nenhuma rota observada para o alvo.")
		if l.Coverage != CoverageComplete {
			l.set(StateUnknown, "rede", "Rede: indeterminado, cobertura "+l.Coverage.String()+".")
		}
		return l, out, cut
	case 1:
		l.setTail(out[0].State, "rede-rota", out[0].head, out[0].tail)
		return settle(l, "Rede"), out, cut
	}
	worstState, n := StateReady, 0
	for _, r := range out {
		if r.State > worstState {
			worstState, n = r.State, 0
		}
		if r.State == worstState {
			n++
		}
	}
	l.Affected = N(int64(n))
	switch {
	case worstState == StateReady:
		l.set(StateReady, "rede-rotas", fmt.Sprintf("Rede: %d rotas sem elo quebrado nos objetos lidos. Tráfego não testado.", len(out)))
	case worstState == StateBroken && n < len(out):
		l.set(StateAttention, "rede-rotas", fmt.Sprintf("Rede: %d/%d rotas com elo quebrado; veredito por rota. Tráfego não testado.", n, len(out)))
	default:
		l.set(worstState, "rede-rotas", fmt.Sprintf("Rede: %d/%d rotas com estado %s; veredito por rota. Tráfego não testado.", n, len(out), worstState))
	}
	return settle(l, "Rede"), out, cut
}

func hpaLink(f facts) Link {
	t := f.in.Target
	l := Link{ID: LinkHPA, Coverage: f.in.HPASource.Coverage}
	if t.Kind != KindDeployment && t.Kind != KindStatefulSet {
		l.set(StateNotApplicable, "hpa", "HPA: não aplicável a "+safe(string(t.Kind))+".")
		return l
	}
	var matches []HPA
	for _, h := range f.in.HPAs {
		if h.TargetKind == string(t.Kind) && h.TargetName == t.Name {
			matches = append(matches, h)
		}
	}
	if len(matches) == 0 {
		if l.Coverage == CoverageComplete {
			l.set(StateNotApplicable, "hpa", "HPA: nenhum aplicável observado.")
			return l
		}
		l.set(StateUnknown, "hpa", "HPA: indeterminado, cobertura "+l.Coverage.String()+".")
		return l
	}
	uids := map[string]bool{}
	for _, h := range matches {
		uids[identity(h.UID, "", h.Name)] = true
		l.cite(Evidence{Kind: "HorizontalPodAutoscaler", Name: safe(h.Name), UID: safe(h.UID), Source: "hpa", At: h.LastScale, Rule: rule("hpa"), Text: safe(fmt.Sprintf("alvo por nome %s/%s, sem UID; min %s, max %s, atual %s, desejado %s", h.TargetKind, h.TargetName, h.Min, h.Max, h.Current, h.Desired))})
		citeHPAConditions(h, &l)
	}
	if len(uids) > 1 {
		l.set(StateAttention, "hpa-multiplo", fmt.Sprintf("HPA: %d HPAs referenciam o alvo por nome.", len(uids)))
		return l
	}
	hpaVerdict(matches[0], &l)
	return settle(l, "HPA")
}

func citeHPAConditions(h HPA, l *Link) {
	source := "condição do hpa"
	if generationBehind(h.Generation, h.ObservedGeneration) {
		source = "condição do hpa, geração atual ainda não observada"
	}
	for _, c := range h.Conditions {
		if c.Status == condFalse && (c.Type == "ScalingActive" || c.Type == "AbleToScale") || c.Status == condTrue && c.Type == "ScalingLimited" {
			l.cite(Evidence{Kind: "HorizontalPodAutoscaler", Name: safe(h.Name), UID: safe(h.UID), Source: source, At: c.At, Rule: rule("hpa-condicao"), Text: safe(c.Type + "=" + c.Status + " " + c.Reason + ": " + c.Message)})
		}
	}
}

func hpaVerdict(h HPA, l *Link) {
	if generationBehind(h.Generation, h.ObservedGeneration) {
		l.set(StateUnknown, "hpa-geracao", "HPA: controlador ainda não observou a geração atual.")
		return
	}
	last := "não informada"
	if !h.LastScale.IsZero() {
		last = clock(h.LastScale)
	}
	metric := condition(h.Conditions, "ScalingActive", condFalse, metricReasons...)
	active := condition(h.Conditions, "ScalingActive", condFalse)
	able := condition(h.Conditions, "AbleToScale", condFalse)
	limited := condition(h.Conditions, "ScalingLimited", condTrue)
	switch {
	case metric != nil:
		l.setTail(StateAttention, "hpa-metrica", "HPA sem métrica utilizável segundo o controlador: "+metric.Reason, ".")
	case able != nil:
		l.setTail(StateAttention, "hpa-escala", "HPA: "+able.Reason, "; última escala "+last+".")
	case active != nil:
		l.setTail(StateAttention, "hpa-escala", "HPA: "+active.Reason, "; última escala "+last+".")
	case limited != nil && !h.Desired.Known:
		l.setTail(StateAttention, "hpa-limitado", "HPA: escala limitada segundo o controlador ("+limited.Reason, "); réplicas desejadas não lidas.")
	case limited != nil:
		l.setTail(StateAttention, "hpa-limitado", fmt.Sprintf("HPA: escala limitada a %s réplicas (%s", h.Desired, limited.Reason), ").")
	case h.Current.Known && h.Max.Known && h.Current.Value >= h.Max.Value:
		l.set(StateAttention, "hpa-limite", "HPA no máximo; isso não prova saturação.")
	case h.Current.Known && h.Min.Known && h.Max.Known && h.Current.Value <= h.Min.Value:
		l.set(StateReady, "hpa-limite", "HPA no mínimo; isso não prova saturação.")
	case !h.Current.Known || !h.Min.Known || !h.Max.Known:
		l.set(StateUnknown, "hpa", "HPA: réplicas atuais ou limites não lidos.")
	default:
		l.set(StateReady, "hpa", fmt.Sprintf("HPA: %s réplicas entre %s e %s.", h.Current, h.Min, h.Max))
	}
}

func (s *Selector) matches(labels map[string]string) (bool, bool) {
	if s == nil {
		return false, true
	}
	for _, k := range sortedKeys(s.MatchLabels) {
		if v, ok := labels[k]; !ok || v != s.MatchLabels[k] {
			return false, true
		}
	}
	for _, r := range s.Expressions {
		v, has := labels[r.Key]
		switch r.Operator {
		case "In":
			if !has || !slices.Contains(r.Values, v) {
				return false, true
			}
		case "NotIn":
			if has && slices.Contains(r.Values, v) {
				return false, true
			}
		case "Exists":
			if !has {
				return false, true
			}
		case "DoesNotExist":
			if has {
				return false, true
			}
		default:
			return false, false
		}
	}
	return true, true
}

func pdbLink(f facts) Link {
	l := Link{ID: LinkPDB, Coverage: worst(f.in.PDBSource.Coverage, f.podCover)}
	if len(f.pods) == 0 {
		l.set(StateNotApplicable, "pdb", "PDB: nenhum pod relacionado observado.")
		if f.podCover != CoverageComplete {
			l.set(StateUnknown, "pdb", "PDB: indeterminado, pods com cobertura "+f.podCover.String()+".")
		}
		return l
	}
	var selecting []PDB
	uncertain := false
	for _, b := range f.in.PDBs {
		for _, p := range f.pods {
			ok, known := b.Selector.matches(p.Labels)
			if !known {
				uncertain = true
			}
			if ok {
				selecting = append(selecting, b)
				break
			}
		}
	}
	for _, b := range selecting {
		policy := safe(b.UnhealthyPolicy)
		if policy == "" {
			policy = "não informada"
		}
		l.cite(Evidence{Kind: "PodDisruptionBudget", Name: safe(b.Name), UID: safe(b.UID), Source: "pdb", Rule: rule("pdb"), Text: safe(fmt.Sprintf("disruptionsAllowed %s, saudáveis %s/%s, esperados %s, unhealthyPodEvictionPolicy %s", b.DisruptionsAllowed, b.CurrentHealthy, b.DesiredHealthy, b.Expected, policy))})
	}
	switch {
	case uncertain:
		l.set(StateUnknown, "pdb", "PDB: seletor com operador não suportado; avaliação de eviction indeterminada.")
	case len(selecting) == 0 && l.Coverage == CoverageComplete:
		l.set(StateNotApplicable, "pdb", "PDB: nenhum aplicável observado.")
	case len(selecting) == 0:
		l.set(StateUnknown, "pdb", "PDB: indeterminado, cobertura "+l.Coverage.String()+".")
	case distinctBy(selecting, func(b PDB) string { return identity(b.UID, "", b.Name) }) > 1:
		l.set(StateUnknown, "pdb-multiplo", fmt.Sprintf("PDB: %d PDBs selecionam os pods; avaliação de eviction indeterminada.", distinctBy(selecting, func(b PDB) string { return identity(b.UID, "", b.Name) })))
	case generationBehind(selecting[0].Generation, selecting[0].ObservedGeneration):
		l.set(StateUnknown, "pdb-geracao", "PDB: status ainda não reflete a geração atual.")
	case !selecting[0].DisruptionsAllowed.Known:
		l.set(StateUnknown, "pdb", "PDB: disruptionsAllowed não lido.")
	case selecting[0].DisruptionsAllowed.Value == 0:
		l.Next = "PDB não limita rolling update; pode impedir eviction durante drain."
		l.set(StateAttention, "pdb-sem-margem", "PDB: budget observado sem margem; pode impedir eviction.")
	default:
		l.set(StateReady, "pdb", fmt.Sprintf("PDB: margem de %d disrupções observada.", selecting[0].DisruptionsAllowed.Value))
	}
	return settle(l, "PDB")
}
