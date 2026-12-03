package netpath

import (
	"testing"

	"github.com/vynazevedo/lazykube/internal/data"
)

func TestSelectsDelegates(t *testing.T) {
	sel := data.Labels{{Key: "app", Value: "a"}}
	if !Selects(sel, data.Labels{{Key: "app", Value: "a"}, {Key: "x", Value: "y"}}) || Selects(sel, data.Labels{{Key: "app", Value: "b"}}) || Selects(nil, sel) {
		t.Fatal("Selects")
	}
}
