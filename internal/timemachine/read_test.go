package timemachine

import (
	"context"
	"time"
)

type FieldChange struct {
	Field         Field
	Before        string
	After         string
	Hidden        bool
	Indeterminate bool
}

type Change struct {
	Seq     uint64
	At      time.Time
	Kind    Kind
	Object  ObjectID
	Label   string
	Op      Op
	First   bool
	Fields  []FieldChange
	Omitted Omission
	summary string
}

func (c Change) Summary() string { return c.summary }

func asChange(r Row) Change {
	c := Change{Seq: r.Seq, At: r.Time(), Kind: r.Kind, Object: r.Object, Label: r.Label(), Op: r.Op, First: r.First, Omitted: r.Omitted, summary: r.Summary()}
	for _, f := range r.Changed() {
		c.Fields = append(c.Fields, FieldChange{Field: f.Field, Before: f.Before.String(), After: f.After.String(), Hidden: f.Hidden, Indeterminate: f.Indeterminate})
	}
	return c
}

func relative(j *Journal, req ReadRequest) ReadRequest {
	for _, p := range []*Page{&req.A, &req.B} {
		if p.Before > 0 {
			p.Before += j.seqBase
		}
	}
	return req
}

func readRows(j *Journal, req ReadRequest) ([2][]Row, error) {
	var out [2][]Row
	req = relative(j, req)
	c, err := j.Register(ConsumerSpec{Lines: 1, Width: 1})
	if err != nil {
		return out, err
	}
	defer func() { _ = c.Close(context.Background()) }()
	l, err := c.Open()
	if err != nil {
		return out, err
	}
	err = l.Read(context.Background(), req, func(v View) error {
		for side := range out {
			for i := range v.Len(Side(side)) {
				r, _ := v.Row(Side(side), i)
				r.Seq -= j.seqBase
				out[side] = append(out[side], r)
			}
		}
		return nil
	})
	return out, err
}

func (j *Journal) Changes(limit int) []Change {
	rows, err := readRows(j, ReadRequest{A: Page{Limit: limit}})
	if err != nil {
		return nil
	}
	out := make([]Change, 0, len(rows[0]))
	for _, r := range rows[0] {
		out = append(out, asChange(r))
	}
	return out
}

func (j *Journal) Records(from, limit int) []Record {
	j.mu.Lock()
	defer j.mu.Unlock()
	from = max(from, 0)
	n := min(max(limit, 0), MaxPage, max(j.count-from, 0))
	out := make([]Record, n)
	for i := range out {
		out[i] = j.record(int32(from + i))
	}
	return out
}
