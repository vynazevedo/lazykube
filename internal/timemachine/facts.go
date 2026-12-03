package timemachine

type Kind uint8

const (
	KindUnknown Kind = iota
	KindPod
	KindDeployment
	KindStatefulSet
	KindDaemonSet
	KindNode
	KindNamespace
)

func (k Kind) String() string {
	switch k {
	case KindPod:
		return "Pod"
	case KindDeployment:
		return "Deployment"
	case KindStatefulSet:
		return "StatefulSet"
	case KindDaemonSet:
		return "DaemonSet"
	case KindNode:
		return "Node"
	case KindNamespace:
		return "Namespace"
	}
	return "Tipo sem projecao historica"
}

type Phase uint8

const (
	PhaseUnset Phase = iota
	PhasePending
	PhaseRunning
	PhaseSucceeded
	PhaseFailed
	PhaseReportedUnknown
	PhaseActive
	PhaseTerminating
	PhaseUnrecognized
)

func (p Phase) String() string {
	switch p {
	case PhaseUnset:
		return "sem fase"
	case PhasePending:
		return "Pending"
	case PhaseRunning:
		return "Running"
	case PhaseSucceeded:
		return "Succeeded"
	case PhaseFailed:
		return "Failed"
	case PhaseReportedUnknown:
		return "Unknown"
	case PhaseActive:
		return "Active"
	case PhaseTerminating:
		return "Terminating"
	}
	return "valor desconhecido"
}

type Condition uint8

const (
	ConditionUnset Condition = iota
	ConditionTrue
	ConditionFalse
	ConditionReportedUnknown
	ConditionUnrecognized
)

func (c Condition) String() string {
	switch c {
	case ConditionUnset:
		return "sem condicao"
	case ConditionTrue:
		return "True"
	case ConditionFalse:
		return "False"
	case ConditionReportedUnknown:
		return "Unknown"
	}
	return "valor desconhecido"
}

type Strategy uint8

const (
	StrategyUnset Strategy = iota
	StrategyRollingUpdate
	StrategyRecreate
	StrategyOnDelete
	StrategyUnrecognized
)

func (s Strategy) String() string {
	switch s {
	case StrategyUnset:
		return "sem estrategia"
	case StrategyRollingUpdate:
		return "RollingUpdate"
	case StrategyRecreate:
		return "Recreate"
	case StrategyOnDelete:
		return "OnDelete"
	}
	return "valor desconhecido"
}

type Omission uint16

const (
	OmitLabels Omission = 1 << iota
	OmitAnnotations
	OmitEnv
	OmitCommand
	OmitImage
	OmitProbes
	OmitVolumes
	OmitMessages
	OmitAddresses
	OmitSelector
	OmitTruncated
	OmitCutConditions
	OmitCutStatuses
	OmitCutImages
)

type ObjectID [16]byte

type Facts struct {
	Phase          Phase
	Ready          Condition
	Strategy       Strategy
	MemoryPressure Condition
	DiskPressure   Condition
	PIDPressure    Condition
	Unschedulable  bool
	Paused         bool
	Settled        bool
	Desired        int32
	ReadyCount     int32
	Available      int32
	Updated        int32
	Containers     int32
	Restarts       int32
	CPUMilli       int64
	MemoryBytes    int64
	Image          [8]byte
}

type projection struct {
	kind      Kind
	uid       string
	namespace string
	name      string
	facts     Facts
	omitted   Omission
}
