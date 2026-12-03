package desktop

const Schema = 1

const (
	ModeDemo     = "demo"
	maxText      = 96
	maxIncidents = 5
	maxChanges   = 8
)

type Tone string

const (
	ToneOK   Tone = "ok"
	ToneWarn Tone = "warn"
	ToneBad  Tone = "bad"
	ToneIdle Tone = "idle"
)

type Info struct {
	Schema   int    `json:"schema"`
	Mode     string `json:"mode"`
	ReadOnly bool   `json:"readOnly"`
	Version  string `json:"version"`
}

type Count struct {
	Label string `json:"label"`
	Value int    `json:"value"`
	Tone  Tone   `json:"tone"`
}

type CapacityRow struct {
	Resource    string `json:"resource"`
	Requests    string `json:"requests"`
	Limits      string `json:"limits"`
	Allocatable string `json:"allocatable"`
	RequestsOfA string `json:"requestsOfA"`
	LimitsOfA   string `json:"limitsOfA"`
	Tone        Tone   `json:"tone"`
}

type Incident struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	State     string `json:"state"`
	Restarts  int    `json:"restarts"`
	Tone      Tone   `json:"tone"`
}

type Ratio struct {
	Ready int  `json:"ready"`
	Total int  `json:"total"`
	Tone  Tone `json:"tone"`
}

type Change struct {
	Age       string `json:"age"`
	Namespace string `json:"namespace"`
	Object    string `json:"object"`
	Reason    string `json:"reason"`
	Count     int    `json:"count"`
	Tone      Tone   `json:"tone"`
}

type Overview struct {
	Schema      int           `json:"schema"`
	Mode        string        `json:"mode"`
	ReadOnly    bool          `json:"readOnly"`
	Context     string        `json:"context"`
	Scope       string        `json:"scope"`
	Nodes       int           `json:"nodes"`
	Namespaces  int           `json:"namespaces"`
	Pods        int           `json:"pods"`
	PodHealth   []Count       `json:"podHealth"`
	Deployments Ratio         `json:"deployments"`
	Coverage    string        `json:"coverage"`
	Capacity    []CapacityRow `json:"capacity"`
	Incidents   []Incident    `json:"incidents"`
	Changes     []Change      `json:"changes"`
	Omitted     int           `json:"omitted"`
}

func (o Overview) clone() Overview {
	o.PodHealth = append([]Count(nil), o.PodHealth...)
	o.Capacity = append([]CapacityRow(nil), o.Capacity...)
	o.Incidents = append([]Incident(nil), o.Incidents...)
	o.Changes = append([]Change(nil), o.Changes...)
	return o
}
