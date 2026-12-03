package appdiag

import (
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/vynazevedo/lazykube/internal/draw"
	"github.com/vynazevedo/lazykube/internal/netpath"
)

const (
	RuleVersion    = 1
	MaxText        = 512
	MaxPods        = 500
	MaxEvents      = 200
	MaxTimeline    = 200
	MaxRoutes      = 32
	MaxEvidence    = 64
	TimelineWindow = 10 * time.Minute
	AssociationGap = 5 * time.Minute
)

type State int

const (
	StateNotApplicable State = iota
	StateReady
	StateUnknown
	StateAttention
	StateDraining
	StateBroken
)

func (s State) String() string {
	return [...]string{"não aplicável", "pronto", "indeterminado", "atenção", "drenando", "quebrado"}[s]
}

type Coverage int

const (
	CoverageUnknown Coverage = iota
	CoverageComplete
	CoveragePartial
	CoverageCollecting
	CoverageStale
	CoverageNotServed
	CoverageDenied
	CoverageDisabled
)

func (c Coverage) String() string {
	return [...]string{"desconhecida", "completa", "parcial", "coletando", "desatualizada", "não servida", "negada", "desligada"}[c]
}

type Source struct {
	Coverage   Coverage
	Revision   string
	ObservedAt time.Time
}

type Count struct {
	Value int64
	Known bool
}

func N(v int64) Count { return Count{Value: v, Known: true} }

func (c Count) String() string {
	if !c.Known {
		return "?"
	}
	return strconv.FormatInt(c.Value, 10)
}

type Kind string

const (
	KindDeployment  Kind = "Deployment"
	KindStatefulSet Kind = "StatefulSet"
	KindDaemonSet   Kind = "DaemonSet"
	KindJob         Kind = "Job"
	KindCronJob     Kind = "CronJob"
	KindPod         Kind = "Pod"
)

type Target struct {
	Kind            Kind
	Namespace       string
	Name            string
	UID             string
	ResourceVersion string
	Session         uint64
}

type Condition struct {
	Type    string
	Status  string
	Reason  string
	Message string
	At      time.Time
}

type Image struct {
	Container string
	Image     string
}

type Controller struct {
	Kind               Kind
	Namespace          string
	Name               string
	UID                string
	ResourceVersion    string
	OwnerUID           string
	Generation         int64
	ObservedGeneration int64
	Paused             bool
	Desired            Count
	Updated            Count
	Ready              Count
	Available          Count
	Conditions         []Condition
	Strategy           string
	Partition          Count
	CurrentRevision    string
	UpdateRevision     string
	Revision           string
	Images             []Image
	Suspend            bool
	LastSchedule       time.Time
	LastSuccessful     time.Time
	Active             Count
	Succeeded          Count
	Failed             Count
}

type ReplicaSet struct {
	Namespace string
	Name      string
	UID       string
	OwnerUID  string
	Revision  string
	Replicas  Count
	Ready     Count
}

type Termination struct {
	Reason     string
	ExitCode   int32
	FinishedAt time.Time
}

type Container struct {
	Name            string
	WaitingReason   string
	Restarts        int64
	RestartsAtStart Count
	LastTerminated  *Termination
	Readiness       bool
	Liveness        bool
	Startup         bool
}

type Pod struct {
	Namespace       string
	Name            string
	UID             string
	ResourceVersion string
	OwnerUID        string
	Labels          map[string]string
	Phase           string
	Reason          string
	Ready           string
	Scheduled       string
	Containers      []Container
	ObservedSince   time.Time
}

type Event struct {
	UID          string
	Type         string
	Reason       string
	Message      string
	InvolvedKind string
	InvolvedUID  string
	FieldPath    string
	Count        int32
	First        time.Time
	Last         time.Time
	Observed     time.Time
}

type HPA struct {
	Name               string
	UID                string
	TargetKind         string
	TargetName         string
	Min                Count
	Max                Count
	Current            Count
	Desired            Count
	Conditions         []Condition
	LastScale          time.Time
	Generation         int64
	ObservedGeneration int64
}

type Requirement struct {
	Key      string
	Operator string
	Values   []string
}

type Selector struct {
	MatchLabels map[string]string
	Expressions []Requirement
}

type PDB struct {
	Name               string
	UID                string
	Selector           *Selector
	DisruptionsAllowed Count
	CurrentHealthy     Count
	DesiredHealthy     Count
	Expected           Count
	Generation         int64
	ObservedGeneration int64
	UnhealthyPolicy    string
}

type Quota struct {
	Name string
	UID  string
	Hard map[string]string
	Used map[string]string
}

type LimitRange struct {
	Name string
	UID  string
}

type Input struct {
	Target           Target
	Opened           time.Time
	Controller       *Controller
	ControllerSource Source
	Previous         *Controller
	ReplicaSets      []ReplicaSet
	ReplicaSetSource Source
	Jobs             []Controller
	JobSource        Source
	Pods             []Pod
	PodSource        Source
	Events           []Event
	EventSource      Source
	HPAs             []HPA
	HPASource        Source
	PDBs             []PDB
	PDBSource        Source
	Quotas           []Quota
	QuotaSource      Source
	Limits           []LimitRange
	LimitSource      Source
	Network          *netpath.Report
	NetworkSource    Source
}

type LinkID string

const (
	LinkAdmission  LinkID = "recursos"
	LinkScheduling LinkID = "agendamento"
	LinkPods       LinkID = "pods"
	LinkProbes     LinkID = "probes"
	LinkRollout    LinkID = "rollout"
	LinkNetwork    LinkID = "rede"
	LinkHPA        LinkID = "hpa"
	LinkPDB        LinkID = "pdb"
)

func (id LinkID) Label() string {
	switch id {
	case LinkAdmission:
		return "Recursos"
	case LinkScheduling:
		return "Agendamento"
	case LinkPods:
		return "Pods"
	case LinkProbes:
		return "Probes"
	case LinkRollout:
		return "Rollout"
	case LinkNetwork:
		return "Rede"
	case LinkHPA:
		return "HPA"
	case LinkPDB:
		return "PDB"
	}
	return string(id)
}

type Evidence struct {
	Kind            string
	Namespace       string
	Name            string
	UID             string
	ResourceVersion string
	Source          string
	At              time.Time
	Rule            string
	Text            string
}

type Link struct {
	ID       LinkID
	State    State
	Coverage Coverage
	Affected Count
	Observed Count
	Expected Count
	Text     string
	Rule     string
	Evidence []Evidence
	Next     string
	head     string
	tail     string
}

type RouteVerdict struct {
	Title    string
	State    State
	Coverage Coverage
	Verdict  string
	Gaps     []string
	head     string
	tail     string
}

type Report struct {
	Target     Target
	Path       []Link
	Conditions []Link
	Routes     []RouteVerdict
	First      LinkID
	Gaps       []LinkID
	Verdict    string
	Partial    bool
	Truncated  bool
	Timeline   []Entry
}

func (r Report) Link(id LinkID) (Link, bool) {
	for _, l := range append(append([]Link(nil), r.Path...), r.Conditions...) {
		if l.ID == id {
			return l, true
		}
	}
	return Link{}, false
}

func rule(name string) string {
	return "appdiag/" + name + "@" + strconv.Itoa(RuleVersion)
}

var lineBreaks = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ")

func clean(s string) string {
	s = lineBreaks.Replace(s)
	return strings.Join(strings.Fields(draw.Sanitize(s)), " ")
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := max(n-len("…"), 0)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

func safe(s string) string {
	return clip(clean(s), MaxText)
}

func withTail(head, tail string) string {
	tail = clean(tail)
	if tail != "" && strings.ContainsAny(tail[:1], ".;),") {
		return clip(clean(head), MaxText-len(tail)) + tail
	}
	return clip(clean(head), MaxText-len(tail)-1) + " " + tail
}

func clock(t time.Time) string {
	if t.IsZero() {
		return "hora não informada"
	}
	return t.Format("15:04:05")
}

func safeTarget(t Target) Target {
	t.Kind = Kind(safe(string(t.Kind)))
	t.Namespace, t.Name, t.UID, t.ResourceVersion = safe(t.Namespace), safe(t.Name), safe(t.UID), safe(t.ResourceVersion)
	return t
}
