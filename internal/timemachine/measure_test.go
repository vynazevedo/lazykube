package timemachine

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/metrics"
	"strconv"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

const (
	measureMode    = "LAZYKUBE_TM_MEASURE"
	measureLimit   = "LAZYKUBE_TM_LIMIT"
	measureSteps   = "LAZYKUBE_TM_STEPS"
	measureMarker  = "TM-MEASURE "
	measureRepeats = 5
	measureGOGC    = "1"
	readEvery      = 512
	afterPause     = 4096
	maxSteps       = 2_000_000
)

type measureResult struct {
	Base       int64
	Live       int64
	Points     []int64
	ObjPeak    int64
	LivePeak   int64
	ObjBase    int64
	LiveBase   int64
	Obs        [phases][metricsUsed][]int32
	Invalid    int
	LedgerAt   []int64
	LedgerUsed int64
	LedgerPeak int64
	Over       bool
	Paused     bool
	Steps      int
	Records    int
	Objects    int
	RSS        int64
	HWM        int64
}

type generator struct {
	images []string
	pad    [3]string
}

func newGenerator() *generator {
	g := &generator{images: make([]string, maxImages)}
	for i := range g.images {
		g.images[i] = fmt.Sprintf("%s-%02d", strings.Repeat("r", maxImageBytes-3), i)
	}
	g.pad = [3]string{strings.Repeat("n", 54), strings.Repeat("p", 244), strings.Repeat("u", 119)}
	return g
}

func (g *generator) pod(id, restarts int, worst bool) *corev1.Pod {
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: fmt.Sprintf("%s-%08d", g.pad[0], id%4096), Name: fmt.Sprintf("%s-%08d", g.pad[1], id), UID: types.UID(fmt.Sprintf("%s-%08d", g.pad[2], id))},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{{Ready: true, RestartCount: int32(restarts)}}},
	}
	if worst {
		for k, image := range g.images {
			pod.Spec.Containers = append(pod.Spec.Containers, corev1.Container{Name: "c" + strconv.Itoa(k), Image: image})
		}
		for range maxConditions {
			pod.Status.Conditions = append(pod.Status.Conditions, corev1.PodCondition{Type: "Other", Status: corev1.ConditionTrue})
		}
		return pod
	}
	pod.Spec.Containers = []corev1.Container{{Name: "app", Image: g.images[id%maxImages]}}
	return pod
}

const (
	phaseStep = iota
	phaseBeforeGC
	phaseAfterGC
	phases
)

const (
	metricObjects = iota
	metricCollector
	metricsUsed
)

type sampler struct {
	samples  []metrics.Sample
	book     *Ledger
	history  bool
	on       bool
	phase    int
	at       int
	objPeak  int64
	livePeak int64
	invalid  int
	obs      [phases][metricsUsed][]int32
	points   []int64
	ledger   []int64
}

func newSampler(history bool) *sampler {
	n := maxSteps/readEvery + 2
	s := &sampler{history: history, samples: []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}, {Name: "/gc/heap/live:bytes"}},
		points: make([]int64, 0, n), ledger: make([]int64, 0, n)}
	unset := int32(math.MaxInt32)
	if history {
		unset = math.MinInt32
	}
	for p := range s.obs {
		size := n
		if p == phaseStep {
			size = maxSteps
		}
		for m := range s.obs[p] {
			s.obs[p][m] = make([]int32, size)
			for i := range s.obs[p][m] {
				s.obs[p][m][i] = unset
			}
		}
	}
	return s
}

func (s *sampler) read() int64 {
	metrics.Read(s.samples)
	return s.value(s.samples[0])
}

func (s *sampler) value(m metrics.Sample) int64 {
	if m.Value.Kind() == metrics.KindUint64 && m.Value.Uint64() <= math.MaxInt64 {
		return int64(m.Value.Uint64())
	}
	s.invalid++
	return 0
}

func (s *sampler) point(l *Ledger) {
	s.phase, s.at = phaseBeforeGC, len(s.points)
	s.sample()
	runtime.GC()
	s.phase = phaseAfterGC
	s.sample()
	s.points = append(s.points, s.read())
	var used int64
	if l != nil {
		used = l.Usage().Used
	}
	s.ledger = append(s.ledger, used)
}

func (s *sampler) sample() {
	obj := s.read()
	live := s.value(s.samples[1])
	s.objPeak, s.livePeak = max(s.objPeak, obj), max(s.livePeak, live)
	if !s.on {
		return
	}
	if s.book != nil {
		used := s.book.Usage().Used
		obj, live = obj-used, live-used
	}
	s.record(obj, live)
}

func (s *sampler) record(obj, live int64) {
	for m, v := range [metricsUsed]int64{obj, live} {
		if v <= math.MinInt32 || v >= math.MaxInt32 {
			s.invalid++
		}
		x := int32(max(min(v, math.MaxInt32-1), math.MinInt32+1))
		cell := &s.obs[s.phase][m][s.at]
		if s.history {
			*cell = max(*cell, x)
		} else {
			*cell = min(*cell, x)
		}
	}
}

func statusKB(field string) int64 {
	raw, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0
	}
	for line := range strings.SplitSeq(string(raw), "\n") {
		if rest, ok := strings.CutPrefix(line, field+":"); ok {
			kb, _ := strconv.ParseInt(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rest), "kB")), 10, 64)
			return kb << 10
		}
	}
	return 0
}

func liveHeap() int64 {
	runtime.GC()
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return int64(m.HeapAlloc)
}

func runLoad(limit int64, history bool, steps int) (measureResult, error) {
	g := newGenerator()
	clock := &stepClock{now: DemoStart}
	var (
		ledger    *Ledger
		j         *Journal
		consumers [readSlots]*Consumer
		leases    [readSlots]*ReadLease
		control   projector
	)
	control.ready()
	s := newSampler(history)
	base := liveHeap()
	s.sample()
	objBase, liveBase := s.objPeak, s.livePeak
	s.objPeak, s.livePeak = 0, 0
	if history {
		var err error
		if ledger, err = newLedger(limit); err != nil {
			return measureResult{}, err
		}
		if j, err = openJournal(clock, Options{}, ledger); err != nil {
			return measureResult{}, err
		}
		for i := range consumers {
			if consumers[i], err = j.Register(ConsumerSpec{Lines: 48, Width: 160, Serialize: 64 << 10}); err != nil {
				return measureResult{}, err
			}
			if leases[i], err = consumers[i].Open(); err != nil {
				return measureResult{}, err
			}
		}
	}
	if history {
		s.book = ledger
		tableProbe = s.sample
	}
	s.on = true
	s.point(ledger)
	var res measureResult
	cursor := uint64(0)
	pausedAt := -1
	for step := 0; step < maxSteps; step++ {
		clock.now = clock.now.Add(1e9)
		s.phase, s.at = phaseStep, step
		s.sample()
		id := step
		del := false
		switch {
		case step%50 == 49:
			id, del = step-49, true
		case step%50 == 0 && step > 0:
			id = step - 50
		case step%4 == 3:
			id = step - 3
		}
		obj := g.pod(id, step, step%997 == 0)
		if history {
			if del {
				_ = j.Delete(obj)
			} else {
				_ = j.Upsert(obj)
			}
			if ledger.Usage().Used > limit {
				res.Over = true
			}
		} else {
			_, _ = control.project(obj)
		}
		if step%readEvery == 0 {
			s.point(ledger)
			if history {
				for i, l := range leases {
					_ = l.Read(context.Background(), ReadRequest{A: Page{Limit: MaxPage}, B: Page{Before: cursor, Limit: MaxPage}}, func(v View) error {
						s.sample()
						if r, ok := v.Row(SideA, 0); ok {
							cursor = r.Seq - (r.Seq-j.seqBase)/2
						}
						consumers[i].Post(Message{Generation: uint64(step), Cursor: cursor})
						return nil
					})
				}
				if pausedAt < 0 && j.Usage().Paused {
					pausedAt = step
				}
			}
			s.sample()
		}
		if (history && pausedAt >= 0 && step >= pausedAt+afterPause) || (!history && step+1 >= steps) {
			res.Steps = step + 1
			break
		}
	}
	s.point(ledger)
	res.Base = base
	res.Live = liveHeap() - base
	res.Points, res.LedgerAt = s.points, s.ledger
	res.ObjPeak, res.LivePeak, res.ObjBase, res.LiveBase = s.objPeak, s.livePeak, objBase, liveBase
	for m := range metricsUsed {
		res.Obs[phaseStep][m] = s.obs[phaseStep][m][:res.Steps]
		res.Obs[phaseBeforeGC][m] = s.obs[phaseBeforeGC][m][:len(s.points)]
		res.Obs[phaseAfterGC][m] = s.obs[phaseAfterGC][m][:len(s.points)]
	}
	res.Invalid = s.invalid
	if history {
		u := j.Usage()
		lu := ledger.Usage()
		res.LedgerUsed, res.LedgerPeak, res.Paused, res.Records, res.Objects = lu.Used, lu.Peak, u.Paused, u.Records, u.Objects
		for _, c := range consumers {
			if c.Buffer() == nil {
				return res, fmt.Errorf("consumer dropped before the measure")
			}
		}
		runtime.KeepAlive(leases)
		if err := j.Close(context.Background()); err != nil {
			return res, err
		}
	}
	res.RSS, res.HWM = statusKB("VmRSS"), statusKB("VmHWM")
	runtime.KeepAlive(g)
	return res, nil
}

func TestMeasureChild(t *testing.T) {
	mode := os.Getenv(measureMode)
	if mode == "" {
		t.Skip("runs only as a measurement subprocess")
	}
	switch mode {
	case "fake-exit":
		t.Fatal("measurement child failed on purpose")
	case "fake-none":
		fmt.Println("no marker here")
		return
	case "fake-invalid":
		fmt.Println(measureMarker + "{not json")
		return
	case "fake-truncated":
		raw, _ := json.Marshal(measureResult{Steps: 3, Points: []int64{1, 2}})
		fmt.Println(measureMarker + string(raw[:len(raw)/2]))
		return
	case "fake-two":
		fmt.Println(measureMarker + "{}")
		fmt.Println(measureMarker + "{}")
		return
	}
	limit, err := strconv.ParseInt(os.Getenv(measureLimit), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	steps, _ := strconv.Atoi(os.Getenv(measureSteps))
	res, err := runLoad(limit, mode == "history", steps)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Println(measureMarker + string(raw))
}

type childRunner func(mode string, limit int64, steps int) (measureResult, error)

func tail(out string) string {
	const keep = 4096
	if len(out) > keep {
		return "..." + out[len(out)-keep:]
	}
	return out
}

func child(mode string, limit int64, steps int) (measureResult, error) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestMeasureChild$", "-test.count=1", "-test.v")
	cmd.Env = append(os.Environ(), measureMode+"="+mode, measureLimit+"="+strconv.FormatInt(limit, 10), measureSteps+"="+strconv.Itoa(steps), "GOGC="+measureGOGC, "GOMEMLIMIT=off", "KUBECONFIG=/dev/null")
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return measureResult{}, fmt.Errorf("the %s child for %d failed: %w\n%s", mode, limit, err, tail(out.String()))
	}
	var found []string
	for line := range strings.Lines(out.String()) {
		if raw, ok := strings.CutPrefix(strings.TrimSpace(line), measureMarker); ok {
			found = append(found, raw)
		}
	}
	if len(found) != 1 {
		return measureResult{}, fmt.Errorf("the %s child for %d printed %d measurements, one expected\n%s", mode, limit, len(found), tail(out.String()))
	}
	var res measureResult
	if err := json.Unmarshal([]byte(found[0]), &res); err != nil {
		return measureResult{}, fmt.Errorf("the %s child for %d printed an unreadable measurement: %w", mode, limit, err)
	}
	return res, nil
}

func measureRound(limit int64, run childRunner, logf func(string, ...any)) verdict {
	var runs, controlRuns []measureResult
	for i := range measureRepeats {
		h, err := run("history", limit, 0)
		if err != nil {
			return gateFailed("repetition %d: %v", i, err)
		}
		c, err := run("control", limit, h.Steps)
		if err != nil {
			return gateFailed("repetition %d: %v", i, err)
		}
		if c.Steps != h.Steps || len(c.Points) != len(h.Points) {
			return gateFailed("repetition %d: the control ran %d steps and %d points, the history %d and %d", i, c.Steps, len(c.Points), h.Steps, len(h.Points))
		}
		runs = append(runs, h)
		controlRuns = append(controlRuns, c)
	}
	return judgeRound(limit, runs, controlRuns, logf)
}

func spread(xs []int64) (mean, lo, hi int64, sd float64) {
	lo, hi = math.MaxInt64, math.MinInt64
	var sum float64
	for _, x := range xs {
		sum += float64(x)
		lo, hi = min(lo, x), max(hi, x)
	}
	m := sum / float64(len(xs))
	for _, x := range xs {
		sd += (float64(x) - m) * (float64(x) - m)
	}
	return int64(m), lo, hi, math.Sqrt(sd / float64(len(xs)))
}

type pointExcess struct {
	at, inc, reserved int64
}

func worstPoint(h measureResult, controls []measureResult) (worst pointExcess, peak int64) {
	worst.inc = math.MinInt64
	for k, p := range h.Points {
		var sum int64
		for _, c := range controls {
			sum += c.Points[k] - c.Base
		}
		inc := p - h.Base - sum/int64(len(controls))
		reserved := h.LedgerAt[k] - MeasureAllowance
		peak = max(peak, inc)
		if worst.inc == math.MinInt64 || inc-reserved > worst.inc-worst.reserved {
			worst = pointExcess{at: int64(k), inc: inc, reserved: reserved}
		}
	}
	return worst, peak
}

func pointNoise(controls []measureResult) int64 {
	var noise int64
	for k := range controls[0].Points {
		lo, hi := int64(math.MaxInt64), int64(math.MinInt64)
		for _, c := range controls {
			lo, hi = min(lo, c.Points[k]-c.Base), max(hi, c.Points[k]-c.Base)
		}
		noise = max(noise, hi-lo)
	}
	return noise
}

func peakNoise(controls []measureResult, peak func(measureResult) int64) (lo, spread int64) {
	lo, hi := int64(math.MaxInt64), int64(math.MinInt64)
	for _, c := range controls {
		lo, hi = min(lo, peak(c)), max(hi, peak(c))
	}
	return lo, hi - lo
}

func objectsPeak(r measureResult) int64 { return r.ObjPeak - r.ObjBase }

func livePeak(r measureResult) int64 { return r.LivePeak - r.LiveBase }

type stepGap struct {
	phase, at, excess, noise int64
}

func (r measureResult) base(m int) int64 {
	if m == metricObjects {
		return r.ObjBase
	}
	return r.LiveBase
}

func controlNext(c measureResult, m, i int) int32 {
	step, before := c.Obs[phaseStep][m], c.Obs[phaseBeforeGC][m]
	switch {
	case i%readEvery == 0:
		return before[i/readEvery+1]
	case i+1 < len(step):
		return step[i+1]
	}
	return before[len(before)-1]
}

func controlAt(c measureResult, m, phase, i int) int64 {
	v := c.Obs[phase][m][i]
	if phase == phaseStep {
		v = min(v, controlNext(c, m, i))
	}
	return int64(v) - c.base(m)
}

func pairedExcess(h measureResult, controls []measureResult, m int) stepGap {
	worst := stepGap{at: -1, excess: math.MinInt64}
	for phase := range phases {
		for i, v := range h.Obs[phase][m] {
			lo, hi := int64(math.MaxInt64), int64(math.MinInt64)
			for _, c := range controls {
				x := controlAt(c, m, phase, i)
				lo, hi = min(lo, x), max(hi, x)
			}
			excess := int64(v) - h.base(m) - lo
			worst.noise = max(worst.noise, hi-lo)
			if excess > worst.excess {
				worst.phase, worst.at, worst.excess = int64(phase), int64(i), excess
			}
		}
	}
	return worst
}

type verdictKind int

const (
	verdictPass verdictKind = iota
	verdictGate
	verdictInconclusive
)

const measureRounds = 3

type verdict struct {
	kind     verdictKind
	reason   string
	evidence roundEvidence
}

type controlEvidence struct {
	EndSpread   int64 `json:"variacao_no_fim"`
	PointNoise  int64 `json:"ruido_por_ponto_depois_do_gc"`
	PairedNoise int64 `json:"ruido_por_ponto_amostrado"`
	ObjSpread   int64 `json:"incerteza_pico_objetos"`
	LiveSpread  int64 `json:"incerteza_pico_vivo"`
	Allowance   int64 `json:"verba"`
}

type runEvidence struct {
	Increment    int64  `json:"incremental"`
	LedgerPeak   int64  `json:"pico_do_livro"`
	WorstPoint   int64  `json:"pior_ponto_vivo_menos_livro"`
	ObjExcess    int64  `json:"maior_excesso_objetos"`
	ObjNoise     int64  `json:"ruido_objetos"`
	LiveExcess   int64  `json:"maior_excesso_vivo"`
	LiveNoise    int64  `json:"ruido_vivo"`
	Steps        int    `json:"passos"`
	Incompletude string `json:"incompleto,omitempty"`
}

type roundEvidence struct {
	Control controlEvidence `json:"controle"`
	Runs    []runEvidence   `json:"historicos"`
}

type attemptEvidence struct {
	Test     string        `json:"teste"`
	Attempt  int           `json:"tentativa"`
	Rounds   int           `json:"limite_de_rodadas"`
	Outcome  string        `json:"resultado"`
	Reason   string        `json:"motivo,omitempty"`
	Evidence roundEvidence `json:"evidencia"`
}

func (k verdictKind) String() string {
	switch k {
	case verdictGate:
		return "falha de gate"
	case verdictInconclusive:
		return "inconclusivo"
	}
	return "verde"
}

const measureEvidence = "LAZYKUBE_TM_EVIDENCE"

func evidenceFile(t *testing.T) string {
	t.Helper()
	dir := os.Getenv(measureEvidence)
	if dir == "" {
		dir = t.TempDir()
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	name := strings.Map(func(r rune) rune {
		if r == '/' || r == ' ' {
			return '_'
		}
		return r
	}, t.Name())
	return filepath.Join(dir, name+".jsonl")
}

func writeEvidence(path string, e attemptEvidence) error {
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func measureWithEvidence(t *testing.T, round func(attempt int) verdict) verdict {
	t.Helper()
	path := evidenceFile(t)
	t.Logf("evidencia de cada tentativa em %s", path)
	return repeatInconclusive(measureRounds, func(attempt int) verdict {
		return attemptWithEvidence(t, path, attempt, round)
	}, t.Logf)
}

func attemptWithEvidence(t *testing.T, path string, attempt int, round func(attempt int) verdict) (v verdict) {
	t.Helper()
	written := false
	defer func() {
		if written {
			return
		}
		cause := recover()
		reason := fmt.Sprintf("attempt %d ended without a verdict (t.FailNow or runtime.Goexit)", attempt)
		if cause != nil {
			reason = fmt.Sprintf("attempt %d panicked: %v", attempt, cause)
		}
		if err := writeEvidence(path, attemptEvidence{Test: t.Name(), Attempt: attempt, Rounds: measureRounds, Outcome: verdictGate.String(), Reason: reason}); err != nil {
			t.Errorf("%s, and its evidence could not be written either: %v", reason, err)
		}
		if cause != nil {
			panic(cause)
		}
	}()
	v = round(attempt)
	written = true
	if err := writeEvidence(path, attemptEvidence{Test: t.Name(), Attempt: attempt, Rounds: measureRounds, Outcome: v.kind.String(), Reason: v.reason, Evidence: v.evidence}); err != nil {
		t.Errorf("the evidence of attempt %d could not be written: %v", attempt, err)
		return gateFailed("the evidence of attempt %d could not be written, so the round proves nothing: %v", attempt, err)
	}
	return v
}

func gateFailed(format string, args ...any) verdict {
	return verdict{kind: verdictGate, reason: fmt.Sprintf(format, args...)}
}

func judgeRound(limit int64, runs, controlRuns []measureResult, logf func(string, ...any)) verdict {
	var ev roundEvidence
	v := judge(limit, runs, controlRuns, logf, &ev)
	v.evidence = ev
	return v
}

func judge(limit int64, runs, controlRuns []measureResult, logf func(string, ...any), ev *roundEvidence) verdict {
	var controls []int64
	for _, c := range controlRuns {
		controls = append(controls, c.Live)
	}
	cMean, cLo, cHi, cSD := spread(controls)
	noise := pointNoise(controlRuns)
	objLo, objSpread := peakNoise(controlRuns, objectsPeak)
	liveLo, liveSpread := peakNoise(controlRuns, livePeak)
	logf("controle: media %d, min %d, max %d, desvio %.0f, ruido do heap vivo por ponto %d, pico de objetos %d com incerteza %d, pico do vivo do coletor %d com incerteza %d", cMean, cLo, cHi, cSD, noise, objLo, objSpread, liveLo, liveSpread)
	for i, r := range runs {
		if why := incomplete(r); why != "" {
			ev.Runs = append(ev.Runs, runEvidence{Steps: r.Steps, Incompletude: why})
			return gateFailed("history %d is incomplete, which is a failure and never inconclusive: %s", i, why)
		}
	}
	for i, c := range controlRuns {
		if why := incomplete(c); why != "" {
			return gateFailed("control %d is incomplete, which is a failure and never inconclusive: %s", i, why)
		}
	}
	ev.Control = controlEvidence{EndSpread: cHi - cLo, PointNoise: noise, ObjSpread: objSpread, LiveSpread: liveSpread, Allowance: MeasureAllowance}
	var measured []int64
	var pairedNoise int64
	failed := verdict{}
	for i, r := range runs {
		inc := r.Live - cMean
		measured = append(measured, inc)
		reserved := r.LedgerUsed - MeasureAllowance
		worst, pointPeak := worstPoint(r, controlRuns)
		objGap, liveGap := pairedExcess(r, controlRuns, metricObjects), pairedExcess(r, controlRuns, metricCollector)
		pairedNoise = max(pairedNoise, objGap.noise, liveGap.noise)
		ev.Runs = append(ev.Runs, runEvidence{Increment: inc, LedgerPeak: r.LedgerPeak, WorstPoint: worst.inc - worst.reserved, ObjExcess: objGap.excess, ObjNoise: objGap.noise, LiveExcess: liveGap.excess, LiveNoise: liveGap.noise, Steps: r.Steps})
		ev.Control.PairedNoise = pairedNoise
		logf("historico %d: incremental %d, livro %d (pico %d), pico do heap vivo por ponto %d, pior ponto %d com %d vivo e %d no livro, pico de objetos %d e do vivo do coletor %d sobre a base, maior excesso sobre o livro do instante no mesmo ponto do controle %d em objetos (fase %d, indice %d, ruido %d) e %d no vivo do coletor (fase %d, indice %d, ruido %d), registros %d, objetos %d, passos %d, RSS %d, HWM %d",
			i, inc, r.LedgerUsed, r.LedgerPeak, pointPeak, worst.at, worst.inc, worst.reserved, objectsPeak(r), livePeak(r), objGap.excess, objGap.phase, objGap.at, objGap.noise, liveGap.excess, liveGap.phase, liveGap.at, liveGap.noise, r.Records, r.Objects, r.Steps, r.RSS, r.HWM)
		if failed.kind == verdictGate {
			continue
		}
		switch {
		case r.Over:
			failed = gateFailed("the ledger passed %d", limit)
		case !r.Paused:
			failed = gateFailed("the load never reached the cap")
		case inc > limit:
			failed = gateFailed("the live history heap %d passed the %d cap", inc, limit)
		case inc-reserved > MeasureAllowance:
			failed = gateFailed("the live heap %d exceeds the ledger %d by more than the %d allowance", inc, reserved, MeasureAllowance)
		case pointPeak > limit:
			failed = gateFailed("the live history heap reached %d at a sampled point, past the %d cap", pointPeak, limit)
		case worst.inc-worst.reserved > MeasureAllowance:
			failed = gateFailed("at point %d the live heap %d exceeds the ledger %d by more than the %d allowance", worst.at, worst.inc, worst.reserved, MeasureAllowance)
		case objGap.excess > 0:
			failed = gateFailed("at phase %d index %d the objects heap of the history, less the lowest control at that point, was %d above the ledger of that instant", objGap.phase, objGap.at, objGap.excess)
		case liveGap.excess > 0:
			failed = gateFailed("at phase %d index %d the collector live heap of the history, less the lowest control at that point, was %d above the ledger of that instant", liveGap.phase, liveGap.at, liveGap.excess)
		}
	}
	if failed.kind == verdictGate {
		return failed
	}
	if cHi-cLo > MeasureAllowance || noise > MeasureAllowance || pairedNoise > MeasureAllowance {
		return verdict{kind: verdictInconclusive, reason: fmt.Sprintf("fail closed: the controls vary %d bytes at the end, %d at one point after the collector and %d at one sampled point, more than the %d allowance, so nothing can be concluded", cHi-cLo, noise, pairedNoise, MeasureAllowance)}
	}
	mean, _, hi, sd := spread(measured)
	logf("incremental: media %d, max %d, desvio %.0f", mean, hi, sd)
	return verdict{}
}

func incomplete(r measureResult) string {
	switch {
	case r.Invalid > 0:
		return fmt.Sprintf("%d samples were missing, of the wrong kind or saturated", r.Invalid)
	case r.Steps <= 0 || len(r.Points) < 2 || len(r.LedgerAt) != len(r.Points):
		return fmt.Sprintf("%d steps, %d points and %d ledger readings", r.Steps, len(r.Points), len(r.LedgerAt))
	}
	for phase := range phases {
		want := len(r.Points)
		if phase == phaseStep {
			want = r.Steps
		}
		for m := range metricsUsed {
			v := r.Obs[phase][m]
			if len(v) != want {
				return fmt.Sprintf("phase %d metric %d has %d samples, %d expected", phase, m, len(v), want)
			}
			for i, x := range v {
				if x == math.MinInt32 || x == math.MaxInt32 {
					return fmt.Sprintf("phase %d metric %d index %d was never sampled", phase, m, i)
				}
			}
		}
	}
	return ""
}

func repeatInconclusive(rounds int, round func(attempt int) verdict, logf func(string, ...any)) verdict {
	var v verdict
	for attempt := 1; attempt <= rounds; attempt++ {
		v = round(attempt)
		if v.kind != verdictInconclusive {
			return v
		}
		logf("rodada %d de %d inconclusiva, a rodada inteira se repete se houver outra: %s", attempt, rounds, v.reason)
	}
	v.reason = fmt.Sprintf("%d rodadas inconclusivas seguidas: %s", rounds, v.reason)
	return v
}

func TestHistoryMemoryStaysWithinTheLedger(t *testing.T) {
	if raceBuild {
		t.Skip("the measurement runs in the normal build; -race inflates memory and proves nothing about it")
	}
	if os.Getenv(measureMode) != "" {
		t.Skip("inside a measurement subprocess")
	}
	for _, limit := range []int64{8 << 20, 64 << 20} {
		t.Run(strconv.FormatInt(limit>>20, 10)+"MiB", func(t *testing.T) {
			v := measureWithEvidence(t, func(attempt int) verdict {
				t.Logf("rodada %d", attempt)
				return measureRound(limit, child, t.Logf)
			})
			if v.kind != verdictPass {
				t.Fatal(v.reason)
			}
			if runtime.GOOS != "linux" {
				t.Log("RSS nao medido nesta plataforma: lacuna declarada, sem gate de RSS")
			}
		})
	}
}

func TestOnlyInconclusiveRoundsRepeat(t *testing.T) {
	gate := verdict{kind: verdictGate, reason: "gate"}
	unsure := verdict{kind: verdictInconclusive, reason: "ruido"}
	for _, c := range []struct {
		name   string
		rounds []verdict
		calls  int
		logs   int
		want   verdictKind
	}{
		{"a gate failure never repeats", []verdict{gate, {}, {}}, 1, 0, verdictGate},
		{"three inconclusive rounds in a row fail", []verdict{unsure, unsure, unsure, {}}, 3, 3, verdictInconclusive},
		{"an inconclusive round repeats and may pass", []verdict{unsure, {}}, 2, 1, verdictPass},
		{"a gate failure after an inconclusive round stops", []verdict{unsure, gate, {}}, 2, 1, verdictGate},
		{"a passing round ends at once", []verdict{{}, gate}, 1, 0, verdictPass},
	} {
		calls, logs := 0, 0
		v := repeatInconclusive(measureRounds, func(attempt int) verdict {
			calls++
			if attempt != calls {
				t.Fatal(attempt, calls)
			}
			return c.rounds[attempt-1]
		}, func(string, ...any) { logs++ })
		if calls != c.calls || logs != c.logs || v.kind != c.want {
			t.Fatalf("%s: %d rounds, %d logged repeats, verdict %d", c.name, calls, logs, v.kind)
		}
		if c.want == verdictInconclusive && !strings.Contains(v.reason, "3 rodadas inconclusivas") {
			t.Fatal(v.reason)
		}
	}
}

func TestAGateFailureInANoisyRoundIsNotInconclusive(t *testing.T) {
	quiet := func(live int64) measureResult { return complete(live, 0) }
	history := complete(1<<20, -1<<20)
	history.LedgerUsed, history.Paused = MeasureAllowance, true
	noisy := []measureResult{quiet(0), quiet(2*MeasureAllowance + 2)}
	logf := func(string, ...any) {}
	if v := judgeRound(64<<20, []measureResult{history}, noisy, logf); v.kind != verdictInconclusive {
		t.Fatalf("noisy controls with no gate failure are inconclusive: %+v", v)
	}
	if v := judgeRound(64<<20, []measureResult{history}, []measureResult{quiet(1 << 20), quiet(1 << 20)}, logf); v.kind != verdictPass {
		t.Fatalf("%+v", v)
	}
	over := history
	over.Over = true
	if v := judgeRound(64<<20, []measureResult{history, over}, noisy, logf); v.kind != verdictGate {
		t.Fatalf("a gate failure stands even when the controls are noisy, so it is never repeated away: %+v", v)
	}
	stalled := history
	stalled.Paused = false
	if v := judgeRound(64<<20, []measureResult{over, stalled}, noisy, logf); v.kind != verdictGate || !strings.Contains(v.reason, "the ledger passed") {
		t.Fatalf("the first gate failure is the one reported: %+v", v)
	}
}

func syntheticRun(base int64, step []int32, before, after []int32) measureResult {
	var r measureResult
	r.ObjBase, r.LiveBase = base, base
	for m := range metricsUsed {
		r.Obs[phaseStep][m], r.Obs[phaseBeforeGC][m], r.Obs[phaseAfterGC][m] = step, before, after
	}
	return r
}

func TestPairedGateDoesNotLetAControlPeakElsewhereHideAnExcess(t *testing.T) {
	const base = 1 << 20
	steps := make([]int32, readEvery+2)
	quiet := make([]int32, readEvery+2)
	for i := range quiet {
		quiet[i] = base
	}
	spiky := append([]int32(nil), quiet...)
	spiky[readEvery+1] = base + 1<<20
	history := append([]int32(nil), steps...)
	for i := range history {
		history[i] = base - 1<<20
	}
	history[3] = base + 512<<10
	points := []int32{base, base, base}
	h := syntheticRun(base, history, points, points)
	controls := []measureResult{syntheticRun(base, spiky, points, points), syntheticRun(base, spiky, points, points)}
	gap := pairedExcess(h, controls, metricObjects)
	if gap.excess != 512<<10 || gap.phase != phaseStep || gap.at != 3 {
		t.Fatalf("an excess where the control is low fails even when the control peaks elsewhere: %+v", gap)
	}
	if lo, _ := peakNoise(controls, func(c measureResult) int64 {
		var top int32
		for _, v := range c.Obs[phaseStep][metricObjects] {
			top = max(top, v)
		}
		return int64(top) - c.ObjBase
	}); 512<<10-lo > 0 {
		t.Fatal("the global control peak would have hidden it, which is why the gate pairs points")
	}
	h.Obs[phaseStep][metricObjects][3] = base
	if gap := pairedExcess(h, controls, metricObjects); gap.excess > 0 {
		t.Fatalf("no excess, no failure: %+v", gap)
	}
	rehash := append([]int32(nil), history...)
	rehash[readEvery] = base + 256<<10
	early := append([]int32(nil), quiet...)
	early[readEvery] = base + 1<<20
	h = syntheticRun(base, rehash, []int32{base, base - 1<<20, base}, points)
	if gap := pairedExcess(h, []measureResult{syntheticRun(base, early, points, points)}, metricObjects); gap.excess != 256<<10 || gap.at != readEvery {
		t.Fatalf("a rehash sample inside a step is paired with the lower control around that step: %+v", gap)
	}
}

func complete(live int64, value int32) measureResult {
	r := measureResult{Live: live, Steps: 2, Points: []int64{0, 0}, LedgerAt: []int64{MeasureAllowance, MeasureAllowance}}
	for phase := range phases {
		n := len(r.Points)
		if phase == phaseStep {
			n = r.Steps
		}
		for m := range metricsUsed {
			r.Obs[phase][m] = make([]int32, n)
			for i := range r.Obs[phase][m] {
				r.Obs[phase][m][i] = value
			}
		}
	}
	return r
}

func TestEveryPhaseOfEveryPointIsSampled(t *testing.T) {
	for _, history := range []bool{true, false} {
		s := newSampler(history)
		s.on = true
		s.point(nil)
		s.point(nil)
		for _, phase := range []int{phaseBeforeGC, phaseAfterGC} {
			for m := range metricsUsed {
				for i := range 2 {
					if v := s.obs[phase][m][i]; v == math.MinInt32 || v == math.MaxInt32 {
						t.Fatalf("history %v: phase %d metric %d point %d left as a sentinel", history, phase, m, i)
					}
				}
			}
		}
		if s.invalid != 0 {
			t.Fatal(s.invalid)
		}
	}
}

func TestBothProcessesMeasureEverything(t *testing.T) {
	if raceBuild {
		t.Skip("the measurement runs in the normal build")
	}
	t.Cleanup(func() { tableProbe = func() {} })
	h, err := runLoad(8<<20, true, 0)
	if err != nil {
		t.Fatal(err)
	}
	tableProbe = func() {}
	c, err := runLoad(8<<20, false, h.Steps)
	if err != nil {
		t.Fatal(err)
	}
	for name, r := range map[string]measureResult{"history": h, "control": c} {
		if why := incomplete(r); why != "" {
			t.Fatalf("%s: %s", name, why)
		}
	}
}

func TestIncompleteMeasurementFailsAndIsNeverInconclusive(t *testing.T) {
	if why := incomplete(complete(0, 0)); why != "" {
		t.Fatal(why)
	}
	broken := map[string]func(*measureResult){
		"invalid sample":  func(r *measureResult) { r.Invalid = 1 },
		"no steps":        func(r *measureResult) { r.Steps = 0 },
		"one point":       func(r *measureResult) { r.Points = r.Points[:1] },
		"ledger readings": func(r *measureResult) { r.LedgerAt = r.LedgerAt[:1] },
		"short phase": func(r *measureResult) {
			r.Obs[phaseAfterGC][metricCollector] = r.Obs[phaseAfterGC][metricCollector][:1]
		},
		"missing phase":    func(r *measureResult) { r.Obs[phaseStep][metricObjects] = nil },
		"history sentinel": func(r *measureResult) { r.Obs[phaseAfterGC][metricObjects][0] = math.MinInt32 },
		"control sentinel": func(r *measureResult) { r.Obs[phaseAfterGC][metricCollector][1] = math.MaxInt32 },
	}
	for phase := range phases {
		for m := range metricsUsed {
			for _, sentinel := range []int32{math.MinInt32, math.MaxInt32} {
				broken[fmt.Sprintf("phase %d metric %d sentinel %d", phase, m, sentinel)] = func(r *measureResult) { r.Obs[phase][m][len(r.Obs[phase][m])-1] = sentinel }
			}
		}
	}
	logf := func(string, ...any) {}
	noisy := []measureResult{complete(0, 0), complete(2*MeasureAllowance+2, 0)}
	for name, breakIt := range broken {
		r := complete(1<<20, -1<<20)
		r.LedgerUsed, r.Paused = MeasureAllowance, true
		for i := range phases {
			for m := range metricsUsed {
				r.Obs[i][m] = append([]int32(nil), r.Obs[i][m]...)
			}
		}
		breakIt(&r)
		if incomplete(r) == "" {
			t.Fatalf("%s: accepted as measured", name)
		}
		if v := judgeRound(64<<20, []measureResult{r}, noisy, logf); v.kind != verdictGate {
			t.Fatalf("%s: an incomplete history is a failure even with noisy controls: %+v", name, v)
		}
		c := complete(0, 0)
		breakIt(&c)
		if v := judgeRound(64<<20, []measureResult{complete(1<<20, -1<<20)}, []measureResult{c, complete(0, 0)}, logf); v.kind != verdictGate {
			t.Fatalf("%s: an incomplete control is a failure: %+v", name, v)
		}
	}
	sat := newSampler(true)
	sat.on = true
	for _, v := range []int64{math.MaxInt32 - 1, math.MinInt32 + 1} {
		sat.record(v, v)
	}
	if sat.invalid != 0 {
		t.Fatal(sat.invalid)
	}
	for _, v := range []int64{1 << 40, math.MaxInt32, math.MinInt32, -1 << 40} {
		before := sat.invalid
		sat.record(v, 0)
		if sat.invalid != before+1 {
			t.Fatalf("a value of %d does not fit a sample and is counted as invalid, never clamped silently", v)
		}
	}
	var s sampler
	if v := s.value(metrics.Sample{Name: "/nao/existe:bytes"}); v != 0 || s.invalid != 1 {
		t.Fatal("a sample of the wrong kind is counted as invalid, never as zero bytes measured")
	}
}

const evidenceChild = "LAZYKUBE_TM_EVIDENCE_CHILD"

func TestEvidenceChild(t *testing.T) {
	if os.Getenv(evidenceChild) == "" {
		t.Skip("runs only as the subprocess of TestEvidenceOfEveryAttemptSurvivesWithoutVerbose")
	}
	switch os.Getenv(evidenceChild) {
	case "fatal":
		measureWithEvidence(t, func(int) verdict {
			t.Fatal("tentativa interrompida por t.Fatal")
			return verdict{}
		})
		return
	case "panic":
		measureWithEvidence(t, func(int) verdict {
			panic("tentativa interrompida por panic")
		})
		return
	case "unwritable":
		dir := os.Getenv(measureEvidence)
		if err := os.Mkdir(filepath.Join(dir, "TestEvidenceChild.jsonl"), 0o750); err != nil {
			t.Fatal(err)
		}
		calls := 0
		v := measureWithEvidence(t, func(int) verdict {
			calls++
			return verdict{kind: verdictInconclusive, reason: "ruido"}
		})
		t.Logf("chamadas=%d veredito=%s", calls, v.kind)
		return
	}
	noisy := verdict{kind: verdictInconclusive, reason: "fail closed: controles variaram alem da verba", evidence: roundEvidence{Control: controlEvidence{PairedNoise: MeasureAllowance + 1, Allowance: MeasureAllowance}, Runs: []runEvidence{{ObjExcess: -100, LiveExcess: -200, Steps: 7}}}}
	clean := verdict{evidence: roundEvidence{Control: controlEvidence{PairedNoise: 1, Allowance: MeasureAllowance}, Runs: []runEvidence{{ObjExcess: -300, LiveExcess: -400, Steps: 7}}}}
	if v := measureWithEvidence(t, func(attempt int) verdict {
		t.Logf("rodada %d", attempt)
		return []verdict{noisy, clean}[attempt-1]
	}); v.kind != verdictPass {
		t.Fatal(v.reason)
	}
}

func TestEvidenceOfEveryAttemptSurvivesWithoutVerbose(t *testing.T) {
	if os.Getenv(evidenceChild) != "" || os.Getenv(measureMode) != "" {
		t.Skip("inside a subprocess")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("the go command is not on PATH")
	}
	for _, format := range [][]string{nil, {"-json"}} {
		dir := t.TempDir()
		args := append([]string{"test", "-count=1", "-run", "^TestEvidenceChild$"}, format...)
		cmd := exec.Command("go", append(args, ".")...)
		cmd.Env = append(os.Environ(), evidenceChild+"=1", measureEvidence+"="+dir, "KUBECONFIG=/dev/null")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v\n%s", format, err, out)
		}
		if format == nil && strings.Contains(string(out), "rodada") {
			t.Fatalf("without -v a passing test hides its log, which is why the evidence goes to a file:\n%s", out)
		}
		raw, err := os.ReadFile(filepath.Join(dir, "TestEvidenceChild.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		var got []attemptEvidence
		for line := range strings.Lines(string(raw)) {
			var e attemptEvidence
			if err := json.Unmarshal([]byte(line), &e); err != nil {
				t.Fatal(err)
			}
			got = append(got, e)
		}
		if len(got) != 2 {
			t.Fatalf("%v: one line per attempt: %s", format, raw)
		}
		first, second := got[0], got[1]
		if first.Attempt != 1 || first.Outcome != "inconclusivo" || !strings.Contains(first.Reason, "fail closed") || first.Evidence.Control.PairedNoise != MeasureAllowance+1 || len(first.Evidence.Runs) != 1 || first.Evidence.Runs[0].ObjExcess != -100 {
			t.Fatalf("%v: the inconclusive attempt keeps its reason, noise and margins: %+v", format, first)
		}
		if second.Attempt != 2 || second.Outcome != "verde" || second.Rounds != measureRounds || second.Evidence.Runs[0].LiveExcess != -400 {
			t.Fatalf("%v: the passing attempt is recorded too: %+v", format, second)
		}
	}
}

func evidenceLines(t *testing.T, path string) []attemptEvidence {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got []attemptEvidence
	for line := range strings.Lines(string(raw)) {
		var e attemptEvidence
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("%v: %q", err, line)
		}
		got = append(got, e)
	}
	return got
}

func TestInterruptedAttemptsStillLeaveTheirLine(t *testing.T) {
	if os.Getenv(evidenceChild) != "" || os.Getenv(measureMode) != "" {
		t.Skip("inside a subprocess")
	}
	for mode, want := range map[string]string{
		"fatal":      "ended without a verdict",
		"panic":      "panicked: tentativa interrompida por panic",
		"unwritable": "could not be written",
	} {
		dir := t.TempDir()
		cmd := exec.Command(os.Args[0], "-test.run=^TestEvidenceChild$", "-test.count=1")
		cmd.Env = append(os.Environ(), evidenceChild+"="+mode, measureEvidence+"="+dir, "KUBECONFIG=/dev/null")
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("%s: the interrupted attempt still fails the test\n%s", mode, out)
		}
		if mode == "unwritable" {
			if !strings.Contains(string(out), want) || !strings.Contains(string(out), "chamadas=1 veredito=falha de gate") {
				t.Fatalf("a failed write is reported in the test output and ends the round as a failure, never repeated:\n%s", out)
			}
			continue
		}
		got := evidenceLines(t, filepath.Join(dir, "TestEvidenceChild.jsonl"))
		if len(got) != 1 || got[0].Attempt != 1 || got[0].Outcome != "falha de gate" || !strings.Contains(got[0].Reason, want) {
			t.Fatalf("%s: the attempt left its line before the test failed: %+v\n%s", mode, got, out)
		}
		if mode == "panic" && !strings.Contains(string(out), "tentativa interrompida por panic") {
			t.Fatalf("the panic goes on after the line is written:\n%s", out)
		}
	}
}

func TestChildFailuresAreErrorsNotFatals(t *testing.T) {
	if raceBuild || os.Getenv(measureMode) != "" {
		t.Skip("measurement children run in the normal build")
	}
	for mode, want := range map[string]string{
		"fake-exit":      "child for 8388608 failed",
		"fake-none":      "printed 0 measurements",
		"fake-two":       "printed 2 measurements",
		"fake-invalid":   "unreadable measurement",
		"fake-truncated": "unreadable measurement",
	} {
		if _, err := child(mode, 8<<20, 0); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: %v", mode, err)
		}
	}
}

func TestEveryFailedRoundLeavesItsLine(t *testing.T) {
	if raceBuild || os.Getenv(measureMode) != "" {
		t.Skip("measurement children run in the normal build")
	}
	good := complete(0, 0)
	cases := map[string]struct {
		run  childRunner
		want string
	}{
		"history child exits": {func(mode string, limit int64, steps int) (measureResult, error) {
			if mode == "control" {
				return good, nil
			}
			return child("fake-exit", limit, steps)
		}, "child for 8388608 failed"},
		"control child prints nothing": {func(mode string, limit int64, steps int) (measureResult, error) {
			if mode == "history" {
				return good, nil
			}
			return child("fake-none", limit, steps)
		}, "printed 0 measurements"},
		"invalid json": {func(mode string, limit int64, steps int) (measureResult, error) {
			return child("fake-invalid", limit, steps)
		}, "unreadable"},
		"truncated json": {func(mode string, limit int64, steps int) (measureResult, error) {
			return child("fake-truncated", limit, steps)
		}, "unreadable"},
		"steps diverge": {func(mode string, limit int64, steps int) (measureResult, error) {
			r := complete(0, 0)
			if mode == "control" {
				r.Steps++
			}
			return r, nil
		}, "the control ran 3 steps"},
		"points diverge": {func(mode string, limit int64, steps int) (measureResult, error) {
			r := complete(0, 0)
			if mode == "control" {
				r.Points = append(r.Points, 0)
			}
			return r, nil
		}, "3 points, the history 2 and 2"},
	}
	for name, c := range cases {
		t.Run(strings.ReplaceAll(name, " ", "_"), func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv(measureEvidence, dir)
			calls := 0
			v := measureWithEvidence(t, func(int) verdict {
				calls++
				return measureRound(8<<20, c.run, func(string, ...any) {})
			})
			if v.kind != verdictGate || calls != 1 || !strings.Contains(v.reason, c.want) {
				t.Fatalf("a failed round is a gate failure, never repeated: %+v after %d", v, calls)
			}
			got := evidenceLines(t, evidenceFile(t))
			if len(got) != 1 || got[0].Outcome != "falha de gate" || !strings.Contains(got[0].Reason, c.want) {
				t.Fatalf("the failed attempt left its line with the reason: %+v", got)
			}
		})
	}
}
