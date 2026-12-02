package data

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

type CapacityResource int

const (
	CapacityCPU CapacityResource = iota
	CapacityMemory
)

var CapacityResources = []CapacityResource{CapacityCPU, CapacityMemory}

const (
	nanoPerMilli = int64(1_000_000)
	nanoPerCore  = int64(1_000_000_000)
	bytesPerMi   = int64(1) << 20
	bytesPerGi   = int64(1) << 30
)

type Amount struct {
	Value int64
	Known bool
}

func AmountOf(v int64) Amount {
	return Amount{Value: v, Known: true}
}

type Resources struct {
	CPU    Amount
	Memory Amount
}

func (r Resources) Get(res CapacityResource) Amount {
	a := r.Memory
	if res == CapacityCPU {
		a = r.CPU
	}
	return a.known()
}

func (a Amount) known() Amount {
	if !a.Known {
		return Amount{}
	}
	return a
}

func (r Resources) known() Resources {
	return Resources{CPU: r.CPU.known(), Memory: r.Memory.known()}
}

func addChecked(a, b int64) (int64, bool) {
	if (b > 0 && a > math.MaxInt64-b) || (b < 0 && a < math.MinInt64-b) {
		return 0, false
	}
	return a + b, true
}

func FormatCPU(nanocores int64) string {
	switch {
	case nanocores < 0:
		return "?"
	case nanocores == 0:
		return "0m"
	}
	milli := roundedDiv(nanocores, nanoPerMilli)
	if milli == 0 {
		return "<1m"
	}
	if milli < 1000 {
		return strconv.FormatInt(milli, 10) + "m"
	}
	cores := trimDecimal(float64(nanocores)/float64(nanoPerCore), 2)
	if cores == "1" {
		return "1 core"
	}
	return cores + " cores"
}

func FormatMemory(bytes int64) string {
	switch {
	case bytes < 0:
		return "?"
	case bytes == 0:
		return "0Mi"
	}
	mi := roundedDiv(bytes, bytesPerMi)
	if mi == 0 {
		return "<1Mi"
	}
	if mi < 1024 {
		return strconv.FormatInt(mi, 10) + "Mi"
	}
	return trimDecimal(float64(bytes)/float64(bytesPerGi), 2) + "Gi"
}

func FormatAmount(res CapacityResource, v int64) string {
	if res == CapacityCPU {
		return FormatCPU(v)
	}
	return FormatMemory(v)
}

func roundedDiv(value, unit int64) int64 {
	q := value / unit
	if value%unit >= unit-unit/2 {
		q++
	}
	return q
}

func trimDecimal(v float64, places int) string {
	s := strconv.FormatFloat(v, 'f', places, 64)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	return s
}

type ReadingState string

const (
	ReadingMeasured   ReadingState = "medido"
	ReadingUnknown    ReadingState = "desconhecido"
	ReadingDenied     ReadingState = "negado"
	ReadingNotServed  ReadingState = "API metrics nao servida"
	ReadingCollecting ReadingState = "coletando"
	ReadingPartial    ReadingState = "parcial"
	ReadingStale      ReadingState = "stale"
)

type Reading struct {
	State          ReadingState
	Value          int64
	Observed       int
	Total          int
	Age            time.Duration
	FreshnessKnown bool
	Skew           time.Duration
}

func (r Reading) Text(res CapacityResource) string {
	switch r.State {
	case ReadingMeasured:
		return FormatAmount(res, r.Value)
	case ReadingDenied, ReadingNotServed:
		return string(r.State)
	case ReadingCollecting:
		return fmt.Sprintf("coletando %d/%d", r.Observed, r.Total)
	case ReadingPartial:
		if r.Total <= 0 {
			return FormatAmount(res, r.Value) + " parcial"
		}
		return fmt.Sprintf("%s parcial %d/%d", FormatAmount(res, r.Value), r.Observed, r.Total)
	case ReadingStale:
		return fmt.Sprintf("%s stale: %s", FormatAmount(res, r.Value), r.Age.Round(time.Second))
	}
	if r.Skew > 0 {
		return fmt.Sprintf("? relogio adiantado %s", r.Skew.Round(time.Second))
	}
	return "? desconhecido"
}

type ChannelState string

const (
	ChannelServed     ChannelState = "servido"
	ChannelCollecting ChannelState = "coletando"
	ChannelDenied     ChannelState = "negado"
	ChannelNotServed  ChannelState = "nao servido"
	ChannelUnknown    ChannelState = "desconhecido"
)

type MetricsChannel struct {
	State  ChannelState
	Reason string
}

type UsageSample struct {
	Timestamp time.Time
	Window    time.Duration
	Usage     Resources
}

type ContainerUsage struct {
	Name  string
	Usage Resources
}

type PodUsageSample struct {
	Timestamp  time.Time
	Window     time.Duration
	Containers []ContainerUsage
}

type NodeCondition string

const (
	NodeConditionTrue    NodeCondition = "True"
	NodeConditionFalse   NodeCondition = "False"
	NodeConditionUnknown NodeCondition = ""
)

type NodeTaint struct {
	Key    string
	Value  string
	Effect string
}

type NodeCapacity struct {
	UID             string
	Name            string
	ResourceVersion string
	CreatedAt       time.Time
	Allocatable     Resources
	PodsCapacity    Amount
	Ready           NodeCondition
	MemoryPressure  NodeCondition
	DiskPressure    NodeCondition
	PIDPressure     NodeCondition
	Taints          []NodeTaint
	Unschedulable   bool
	Usage           *UsageSample
}

type ContainerResources struct {
	Name     string
	Kind     ContainerKind
	Requests Resources
	Limits   Resources
}

type PodPhase string

const (
	PodPhasePending   PodPhase = "Pending"
	PodPhaseRunning   PodPhase = "Running"
	PodPhaseSucceeded PodPhase = "Succeeded"
	PodPhaseFailed    PodPhase = "Failed"
	PodPhaseUnknown   PodPhase = "Unknown"
)

type PodCapacity struct {
	UID           string
	Namespace     string
	Name          string
	NodeName      string
	CreatedAt     time.Time
	Phase         PodPhase
	Terminating   bool
	Owner         *OwnerRef
	SpecKnown     bool
	Containers    []ContainerResources
	Overhead      Resources
	PodRequests   Resources
	PodLimits     Resources
	ResizePending bool
	Usage         *PodUsageSample
}

func (p PodCapacity) Terminal() bool {
	return p.Phase == PodPhaseSucceeded || p.Phase == PodPhaseFailed
}

type CapacityScope struct {
	AllNamespaces bool
	Namespaces    []string
}

func (s CapacityScope) Includes(namespace string) bool {
	if s.AllNamespaces {
		return true
	}
	for _, n := range s.Namespaces {
		if n == namespace {
			return true
		}
	}
	return false
}

type CapacitySnapshot struct {
	SessionGeneration uint64
	InventoryRevision uint64
	MetricsRevision   uint64
	ObservedAt        time.Time
	Scope             CapacityScope
	NodeInventory     Coverage
	PodInventory      Coverage
	NodeMetrics       MetricsChannel
	PodMetrics        MetricsChannel
	Nodes             []NodeCapacity
	Pods              []PodCapacity
}
