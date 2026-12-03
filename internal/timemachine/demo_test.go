package timemachine

import (
	"strings"
	"testing"
)

func TestDemoListsRecentChanges(t *testing.T) {
	j, err := NewDemo()
	if err != nil {
		t.Fatal(err)
	}
	u := j.Usage()
	if !u.Synthetic || u.Forbidden != 1 || u.Paused {
		t.Fatalf("%+v", u)
	}
	var got []string
	for _, c := range j.Changes(6) {
		got = append(got, c.At.Format("15:04:05")+" "+c.Label+" | "+c.Summary())
	}
	want := []string{
		"09:03:58 shop/checkout | prontas 3 -> 5, disponiveis 3 -> 5, atualizadas 0 -> 5, rollout observado nao -> sim",
		"09:03:41  | lacuna: remocao sem identidade completa, nada foi inferido",
		"09:03:24 shop/checkout-7f9c5-x2kqp | fase Pending -> valor desconhecido",
		"09:03:07 shop/checkout-7f9c5-x2kqp | primeira observacao",
		"09:02:50 shop/checkout-7f9c5-x2kqp | removido (evento de remocao observado)",
		"09:02:33 demo-node-01 | pressao de memoria False -> True",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("%s", strings.Join(got, "\n"))
	}
	if strings.Contains(exposed(t, j, nil), "demo-only") || strings.Contains(exposed(t, j, nil), "db-credentials") {
		t.Fatal("the demo Secret leaked")
	}
}
