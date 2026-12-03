package netpath

import "github.com/vynazevedo/lazykube/internal/data"

func Selects(selector, labels data.Labels) bool { return selects(selector, labels) }
