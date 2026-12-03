package ui

import (
	"fmt"
	"strconv"

	"github.com/vynazevedo/lazykube/internal/draw"
	"github.com/vynazevedo/lazykube/internal/theme"
	"github.com/vynazevedo/lazykube/internal/timemachine"
)

type ChangesView struct {
	Rows  []timemachine.Row
	Usage timemachine.Usage
}

const (
	changeTimeW  = 8
	changeKindW  = 11
	changeLabelW = 34
	changeGap    = 2
)

func RecentChanges(r draw.Region, ctx Ctx, v ChangesView) {
	inner := Panel(r, "Historico local: ultimas mudancas", true, ctx)
	if inner.W < 10 || inner.H < 3 {
		return
	}
	inner = inner.Inset(1, 0, 1, 0)
	header := "Somente memoria. Estado observado, nao o estado exato do cluster."
	if v.Usage.Synthetic {
		header = "Dados sinteticos do demo. " + header
	}
	y := 0
	for _, line := range draw.Wrap(header, inner.W) {
		if y >= inner.H-2 {
			break
		}
		inner.Text(0, y, line, draw.Fg(theme.Muted))
		y++
	}
	y++
	rows := inner.H - y - 2
	if len(v.Rows) == 0 && rows > 0 {
		inner.Text(0, y, draw.Truncate("Nenhuma mudanca observada ainda.", inner.W), draw.Fg(theme.TextMid))
	}
	for i := range v.Rows {
		if rows <= 0 {
			break
		}
		used := changeRow(inner.Sub(0, y, inner.W, rows), &v.Rows[i])
		y += used
		rows -= used
	}
	changesFooter(inner, v.Usage)
}

func changeRow(r draw.Region, c *timemachine.Row) int {
	color := theme.Text
	switch {
	case c.Op == timemachine.OpGap || c.Op == timemachine.OpPause:
		color = theme.Warn
	case c.Op == timemachine.OpDelete:
		color = theme.Err
	case c.First || c.PrevExpired:
		color = theme.TextMid
	}
	x := r.Text(0, 0, c.Time().Format("15:04:05"), draw.Fg(theme.Muted)) + changeGap
	kind, label := c.Kind.String(), c.Label()
	marker := ""
	switch c.Op {
	case timemachine.OpGap:
		marker = "Lacuna"
	case timemachine.OpPause:
		marker = "Pausa"
	}
	if marker != "" {
		kind, label = marker, marker
	}
	if r.W >= 100 {
		r.Text(x, 0, draw.Truncate(kind, changeKindW), draw.Fg(theme.TextSoft))
		x += changeKindW + changeGap
		if marker != "" {
			label = ""
		}
	}
	labelW := min(changeLabelW, max(r.W/3, 12))
	r.Text(x, 0, draw.Truncate(label, labelW), draw.Fg(theme.TextSoft).WithBold())
	x += labelW + changeGap
	if x >= r.W {
		return 1
	}
	lines := draw.Wrap(c.Summary(), r.W-x)
	for i, line := range lines {
		if i == r.H {
			break
		}
		r.Text(x, i, line, draw.Fg(color))
	}
	return max(1, min(len(lines), r.H))
}

func changesFooter(r draw.Region, u timemachine.Usage) {
	line := fmt.Sprintf("%d registros, %d objetos. Memoria %s de %s.", u.Records, u.Objects, changesSize(u.Used), changesSize(u.Budget))
	if u.Forbidden > 0 {
		line += " Secret recusado: " + strconv.FormatUint(u.Forbidden, 10) + "."
	}
	if u.Unsupported > 0 {
		line += " Sem projecao historica: " + strconv.FormatUint(u.Unsupported, 10) + "."
	}
	r.Text(0, r.H-1, draw.Truncate(line, r.W), draw.Fg(theme.Muted))
	if u.Paused {
		warn := fmt.Sprintf("Gravacao pausada (orcamento de memoria) as %s; %d descartados.", u.PausedAt.Format("15:04:05"), u.Dropped)
		r.Text(0, r.H-2, draw.Truncate(warn, r.W), draw.Fg(theme.Warn).WithBold())
	}
}

func changesSize(b int64) string {
	switch {
	case b >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(b)/(1<<20))
	case b >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(b)/(1<<10))
	}
	return strconv.FormatInt(b, 10) + " B"
}
