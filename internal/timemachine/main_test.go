package timemachine

import (
	"testing"

	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	poisonViews = true
	goleak.VerifyTestMain(m)
}
