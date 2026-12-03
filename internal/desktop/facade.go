package desktop

import (
	"time"

	"github.com/vynazevedo/lazykube/internal/data"
)

type Facade struct {
	info     Info
	overview Overview
}

func NewDemoFacade(version string, now time.Time) *Facade {
	return &Facade{
		info:     Info{Schema: Schema, Mode: ModeDemo, ReadOnly: true, Version: clean(version)},
		overview: demoOverview(data.NewDemo(), now),
	}
}

func (f *Facade) Info() Info {
	return f.info
}

func (f *Facade) Overview() Overview {
	return f.overview.clone()
}
