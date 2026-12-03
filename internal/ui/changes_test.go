package ui

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vynazevedo/lazykube/internal/draw"
	"github.com/vynazevedo/lazykube/internal/timemachine"
)

func demoChanges(t *testing.T) ChangesView {
	t.Helper()
	j, err := timemachine.NewDemo()
	if err != nil {
		t.Fatal(err)
	}
	c, err := j.Register(timemachine.ConsumerSpec{Lines: 48, Width: 160})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(context.Background()) }()
	lease, err := c.Open()
	if err != nil {
		t.Fatal(err)
	}
	var rows []timemachine.Row
	err = lease.Read(context.Background(), timemachine.ReadRequest{A: timemachine.Page{Limit: 40}}, func(v timemachine.View) error {
		for i := range v.Len(timemachine.SideA) {
			r, _ := v.Row(timemachine.SideA, i)
			rows = append(rows, r)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return ChangesView{Rows: rows, Usage: j.Usage()}
}

func TestRecentChangesGoldens(t *testing.T) {
	v := demoChanges(t)
	for _, size := range []struct{ w, h int }{{80, 24}, {130, 40}, {160, 48}} {
		c := canvas(size.w, size.h, func(r draw.Region) { RecentChanges(r, fixedCtx(), v) })
		check(t, "changes_"+strconv.Itoa(size.w)+"x"+strconv.Itoa(size.h), c)
	}
}

func TestRecentChangesFirstValueIsVisible(t *testing.T) {
	v := demoChanges(t)
	c := canvas(80, 24, func(r draw.Region) { RecentChanges(r, fixedCtx(), v) })
	plain := c.Plain()
	for _, want := range []string{"Dados sinteticos do demo", "Somente memoria", "replicas 3 -> 5", "imagem mudou (valor", "omitido)", "Lacuna", "valor desconhecido", "Secret recusado: 1"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("missing %q in\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "demo-only") || strings.Contains(plain, "db-credentials") {
		t.Fatal("demo Secret visible")
	}
}

func TestRecentChangesStates(t *testing.T) {
	empty := canvas(80, 12, func(r draw.Region) {
		RecentChanges(r, fixedCtx(), ChangesView{Usage: timemachine.Usage{Budget: 64 << 20}})
	})
	if p := empty.Plain(); !strings.Contains(p, "Nenhuma mudanca observada ainda.") || strings.Contains(p, "sinteticos") {
		t.Fatal(p)
	}
	at := time.Date(2026, 1, 1, 9, 5, 0, 0, time.UTC)
	row := timemachine.Row{At: at.UnixNano(), Kind: timemachine.KindPod, Op: timemachine.OpUpsert, First: true}
	row.NameLen = uint16(copy(row.Name[:], "ns/a\x1b[31mred\u202e"))
	pause := timemachine.Row{At: at.UnixNano(), Op: timemachine.OpPause}
	hostile := ChangesView{
		Rows:  []timemachine.Row{pause, row},
		Usage: timemachine.Usage{Budget: 1 << 20, Used: 1 << 20, Paused: true, PausedAt: at, Dropped: 7},
	}
	c := canvas(80, 12, func(r draw.Region) { RecentChanges(r, fixedCtx(), hostile) })
	p := c.Plain()
	if strings.ContainsAny(p, "\x1b\u202e") || !strings.Contains(p, "Pausa") || !strings.Contains(p, "gravacao pausada: mudancas seguintes") || !strings.Contains(p, "Gravacao pausada") || !strings.Contains(p, "7 descartados") || strings.Contains(p, "MiB") {
		t.Fatal(p)
	}
	for _, size := range []struct{ w, h int }{{1, 1}, {9, 3}, {12, 4}, {40, 6}} {
		_ = canvas(size.w, size.h, func(r draw.Region) { RecentChanges(r, fixedCtx(), demoChanges(t)) })
	}
}

func TestRecentChangesFooterShowsNoMemoryVolume(t *testing.T) {
	v := demoChanges(t)
	v.Usage.Used, v.Usage.Peak = 60<<20, 63<<20
	for _, size := range []struct{ w, h int }{{80, 24}, {160, 48}} {
		plain := canvas(size.w, size.h, func(r draw.Region) { RecentChanges(r, fixedCtx(), v) }).Plain()
		for _, hidden := range []string{"Memoria", "MiB", "KiB"} {
			if strings.Contains(plain, hidden) {
				t.Fatalf("memory includes records past the horizon and stays off the footer until G2: %q", hidden)
			}
		}
		if !strings.Contains(plain, "nas ultimas 24 h") {
			t.Fatal("the counts say they cover only the horizon")
		}
	}
}
