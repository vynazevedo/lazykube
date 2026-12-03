package timemachine

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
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
	Live       int64
	Peak       int64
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

type sampler struct {
	samples []metrics.Sample
	peak    int64
}

func newSampler() *sampler {
	return &sampler{samples: []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}}
}

func (s *sampler) sample() {
	metrics.Read(s.samples)
	if v := s.samples[0].Value; v.Kind() == metrics.KindUint64 {
		s.peak = max(s.peak, int64(min(v.Uint64(), math.MaxInt64)))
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
	if history {
		var err error
		if ledger, err = NewLedger(limit); err != nil {
			return measureResult{}, err
		}
		if j, err = NewJournal(clock, Options{Ledger: ledger}); err != nil {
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
	base := liveHeap()
	s := newSampler()
	s.sample()
	var res measureResult
	cursor := uint64(0)
	pausedAt := -1
	for step := 0; step < maxSteps; step++ {
		clock.now = clock.now.Add(1e9)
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
			if history {
				for i, l := range leases {
					_ = l.Read(context.Background(), ReadRequest{A: Page{Limit: MaxPage}, B: Page{Before: cursor, Limit: MaxPage}}, func(v *View) error {
						s.sample()
						if r, ok := v.Row(SideA, 0); ok {
							cursor = r.Seq / 2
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
	s.sample()
	res.Live = liveHeap() - base
	res.Peak = s.peak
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

func child(t *testing.T, mode string, limit int64, steps int) measureResult {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestMeasureChild$", "-test.count=1", "-test.v")
	cmd.Env = append(os.Environ(), measureMode+"="+mode, measureLimit+"="+strconv.FormatInt(limit, 10), measureSteps+"="+strconv.Itoa(steps), "GOGC="+measureGOGC, "GOMEMLIMIT=off", "KUBECONFIG=/dev/null")
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("%s %d: %v\n%s", mode, limit, err, out.String())
	}
	sc := bufio.NewScanner(strings.NewReader(out.String()))
	for sc.Scan() {
		if raw, ok := strings.CutPrefix(sc.Text(), measureMarker); ok {
			var res measureResult
			if err := json.Unmarshal([]byte(raw), &res); err != nil {
				t.Fatal(err)
			}
			return res
		}
	}
	t.Fatalf("no measurement in\n%s", out.String())
	return measureResult{}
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

func TestHistoryMemoryStaysWithinTheLedger(t *testing.T) {
	if raceBuild {
		t.Skip("the measurement runs in the normal build; -race inflates memory and proves nothing about it")
	}
	if os.Getenv(measureMode) != "" {
		t.Skip("inside a measurement subprocess")
	}
	for _, limit := range []int64{8 << 20, 64 << 20} {
		t.Run(strconv.FormatInt(limit>>20, 10)+"MiB", func(t *testing.T) {
			var controls, controlPeaks []int64
			var runs []measureResult
			for range measureRepeats {
				h := child(t, "history", limit, 0)
				c := child(t, "control", limit, h.Steps)
				if c.Steps != h.Steps {
					t.Fatalf("the control ran %d steps, the history %d", c.Steps, h.Steps)
				}
				runs = append(runs, h)
				controls = append(controls, c.Live)
				controlPeaks = append(controlPeaks, c.Peak)
			}
			cMean, cLo, cHi, cSD := spread(controls)
			_, _, peakHi, _ := spread(controlPeaks)
			t.Logf("controle: media %d, min %d, max %d, desvio %.0f", cMean, cLo, cHi, cSD)
			if cHi-cLo > MeasureAllowance {
				t.Fatalf("fail closed: the control varies %d bytes, more than the %d allowance, so nothing can be concluded", cHi-cLo, MeasureAllowance)
			}
			var measured []int64
			for i, r := range runs {
				inc := r.Live - cMean
				measured = append(measured, inc)
				reserved := r.LedgerUsed - MeasureAllowance
				peakInc := r.Peak - peakHi
				t.Logf("historico %d: incremental %d, livro %d (pico %d), pico amostrado incremental %d, registros %d, objetos %d, passos %d, RSS %d, HWM %d",
					i, inc, r.LedgerUsed, r.LedgerPeak, peakInc, r.Records, r.Objects, r.Steps, r.RSS, r.HWM)
				switch {
				case r.Over:
					t.Fatalf("the ledger passed %d", limit)
				case !r.Paused:
					t.Fatal("the load never reached the cap")
				case inc > limit:
					t.Fatalf("the live history heap %d passed the %d cap", inc, limit)
				case inc-reserved > MeasureAllowance:
					t.Fatalf("the live heap %d exceeds the ledger %d by more than the %d allowance", inc, reserved, MeasureAllowance)
				case peakInc > r.LedgerPeak:
					t.Fatalf("the sampled peak %d is above the reserved peak %d", peakInc, r.LedgerPeak)
				}
			}
			mean, _, hi, sd := spread(measured)
			t.Logf("incremental: media %d, max %d, desvio %.0f", mean, hi, sd)
			if runtime.GOOS != "linux" {
				t.Log("RSS nao medido nesta plataforma: lacuna declarada, sem gate de RSS")
			}
		})
	}
}
