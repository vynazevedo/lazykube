package desktop

import (
	"time"

	"github.com/vynazevedo/lazykube/internal/data"
)

type Facade struct {
	info     Info
	overview Overview
	topology Topology
}

func NewDemoFacade(version string, now time.Time) *Facade {
	return &Facade{
		info:     Info{Schema: Schema, Mode: ModeDemo, ReadOnly: true, Version: clean(version)},
		overview: demoOverview(data.NewDemo(), now),
		topology: demoTopology(now),
	}
}

func (f *Facade) Info() Info {
	return f.info
}

func (f *Facade) Overview() Overview {
	return f.overview.clone()
}

func (f *Facade) Topology() Topology {
	return f.topology.clone()
}
