package appdiag

import (
	"cmp"
	"fmt"
	"slices"
	"time"
)

type EntryKind string

const (
	EntryImage       EntryKind = "imagem"
	EntryCondition   EntryKind = "condição"
	EntryWarning     EntryKind = "warning"
	EntryTermination EntryKind = "encerramento"
	EntryPod         EntryKind = "pod"
)

type Entry struct {
	Kind        EntryKind
	UID         string
	ID          string
	ServerAt    time.Time
	ObservedAt  time.Time
	Text        string
	Count       int32
	Preexisting bool
	Future      bool
	Associated  bool
}

func (e Entry) Origin() time.Time {
	if !e.ServerAt.IsZero() {
		return e.ServerAt
	}
	return e.ObservedAt
}

func (e Entry) Timed() bool {
	return !e.Origin().IsZero()
}

func entry(kind EntryKind, uid, id string, server, observed time.Time, text string) Entry {
	return Entry{Kind: kind, UID: safe(uid), ID: safe(id), ServerAt: server, ObservedAt: observed, Text: safe(text)}
}

func timeline(f facts, now time.Time) ([]Entry, bool) {
	var out []Entry
	if c := f.ctl; c != nil {
		if prev := f.in.Previous; prev != nil && prev.UID == c.UID && prev.Namespace == c.Namespace {
			before := map[string]string{}
			for _, im := range prev.Images {
				before[im.Container] = im.Image
			}
			for _, im := range c.Images {
				if old, ok := before[im.Container]; ok && old != im.Image {
					out = append(out, entry(EntryImage, c.UID, "imagem/"+im.Container, time.Time{}, f.in.ControllerSource.ObservedAt, fmt.Sprintf("imagem %s %s -> %s observada; snapshot anterior presente", im.Container, old, im.Image)))
				}
			}
		}
		for _, cond := range c.Conditions {
			if cond.Status == condTrue && cond.Type == "Progressing" {
				continue
			}
			out = append(out, entry(EntryCondition, c.UID, "condição/"+cond.Type, cond.At, time.Time{}, fmt.Sprintf("condição %s=%s %s observada", cond.Type, cond.Status, cond.Reason)))
		}
	}
	for _, p := range f.pods {
		for _, m := range podMotives(p) {
			if m.reason != podPending {
				out = append(out, entry(EntryPod, p.UID, "pod/"+m.reason+"/"+m.container, time.Time{}, p.ObservedSince, fmt.Sprintf("pod %s com %s observado", p.Name, m.text())))
			}
		}
		for _, c := range p.Containers {
			if t := c.LastTerminated; t != nil {
				out = append(out, entry(EntryTermination, p.UID, "encerramento/"+c.Name, t.FinishedAt, time.Time{}, fmt.Sprintf("container %s em %s encerrado: %s, exit code %d", c.Name, p.Name, t.Reason, t.ExitCode)))
			}
		}
	}
	for _, e := range f.events {
		if e.Type != typeWarning {
			continue
		}
		w := entry(EntryWarning, e.InvolvedUID, e.UID, e.Last, e.Observed, fmt.Sprintf("Warning %s em %s: %s", e.Reason, e.InvolvedKind, e.Message))
		w.Count = max(e.Count, 0)
		w.Preexisting = !f.in.Opened.IsZero() && e.Last.Before(f.in.Opened)
		out = append(out, w)
	}
	return window(out, now)
}

func window(all []Entry, now time.Time) ([]Entry, bool) {
	from := now.Add(-TimelineWindow)
	kept := all[:0]
	for _, e := range all {
		if e.Timed() && e.Origin().Before(from) {
			continue
		}
		e.Future = e.Origin().After(now)
		kept = append(kept, e)
	}
	slices.SortFunc(kept, func(a, b Entry) int {
		if a.Timed() != b.Timed() {
			if a.Timed() {
				return -1
			}
			return 1
		}
		return cmp.Or(a.Origin().Compare(b.Origin()), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.UID, b.UID), cmp.Compare(a.ID, b.ID), cmp.Compare(a.Text, b.Text))
	})
	cut := false
	if timed := timedCount(kept); timed > MaxTimeline {
		kept, cut = kept[timed-MaxTimeline:], true
	}
	if len(kept) > MaxTimeline {
		kept, cut = kept[:MaxTimeline], true
	}
	associate(kept)
	return kept, cut
}

func timedCount(es []Entry) int {
	n := 0
	for _, e := range es {
		if e.Timed() {
			n++
		}
	}
	return n
}

func associate(es []Entry) {
	for _, anchor := range es {
		if anchor.Kind != EntryImage || !anchor.Timed() {
			continue
		}
		start := anchor.Origin()
		for i := range es {
			e := &es[i]
			if e.Kind == EntryImage || !e.Timed() {
				continue
			}
			if !e.Origin().Before(start) && e.Origin().Sub(start) <= AssociationGap {
				e.Associated = true
			}
		}
	}
}
