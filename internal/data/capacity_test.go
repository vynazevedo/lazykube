package data

import (
	"math"
	"testing"
	"time"
)

func TestCapacityUnits(t *testing.T) {
	for _, tc := range []struct {
		nano int64
		want string
	}{
		{0, "0m"},
		{1, "<1m"},
		{499_999, "<1m"},
		{500_000, "1m"},
		{250_000_000, "250m"},
		{999_499_999, "999m"},
		{999_500_000, "1 core"},
		{1_000_000_000, "1 core"},
		{1_250_000_000, "1.25 cores"},
		{1_500_000_000, "1.5 cores"},
		{4_000_000_000, "4 cores"},
		{12_345_678_901, "12.35 cores"},
		{math.MaxInt64, "9223372036.85 cores"},
		{math.MaxInt64 - nanoPerMilli/2, "9223372036.85 cores"},
		{-1, "?"},
	} {
		if got := FormatCPU(tc.nano); got != tc.want {
			t.Errorf("FormatCPU(%d) = %q, want %q", tc.nano, got, tc.want)
		}
	}
	for _, tc := range []struct {
		bytes int64
		want  string
	}{
		{0, "0Mi"},
		{1, "<1Mi"},
		{bytesPerMi/2 - 1, "<1Mi"},
		{bytesPerMi / 2, "1Mi"},
		{128 * bytesPerMi, "128Mi"},
		{1000 * 1000 * 1000, "954Mi"},
		{1023 * bytesPerMi, "1023Mi"},
		{1023*bytesPerMi + bytesPerMi/2, "1Gi"},
		{bytesPerGi, "1Gi"},
		{bytesPerGi + bytesPerGi/2, "1.5Gi"},
		{16 * bytesPerGi, "16Gi"},
		{1024 * bytesPerGi, "1024Gi"},
		{math.MaxInt64, "8589934592Gi"},
		{math.MaxInt64 - bytesPerMi, "8589934592Gi"},
		{-5, "?"},
	} {
		if got := FormatMemory(tc.bytes); got != tc.want {
			t.Errorf("FormatMemory(%d) = %q, want %q", tc.bytes, got, tc.want)
		}
	}
	if FormatAmount(CapacityCPU, nanoPerCore) != "1 core" || FormatAmount(CapacityMemory, bytesPerGi) != "1Gi" {
		t.Fatal("FormatAmount follows the resource")
	}
}

func TestReadingStatesAreDistinct(t *testing.T) {
	seen := map[string]ReadingState{}
	for _, r := range []Reading{
		{State: ReadingMeasured, Value: 0},
		{State: ReadingUnknown},
		{State: ReadingDenied},
		{State: ReadingNotServed},
		{State: ReadingCollecting, Observed: 1, Total: 2},
		{State: ReadingPartial, Value: 750 * nanoPerMilli, Observed: 8, Total: 10},
		{State: ReadingStale, Value: 250 * nanoPerMilli, Age: 45*time.Second + 300*time.Millisecond},
	} {
		text := r.Text(CapacityCPU)
		if prev, ok := seen[text]; ok && prev != r.State {
			t.Fatalf("%q used by %q and %q", text, prev, r.State)
		}
		seen[text] = r.State
	}
	for text, want := range map[string]ReadingState{
		"0m": ReadingMeasured, "? desconhecido": ReadingUnknown, "negado": ReadingDenied, "API metrics nao servida": ReadingNotServed,
		"coletando 1/2": ReadingCollecting, "750m parcial 8/10": ReadingPartial, "250m stale: 45s": ReadingStale,
	} {
		if seen[text] != want {
			t.Errorf("%q should be %q, got %q", text, want, seen[text])
		}
	}
	if (Reading{}).Text(CapacityCPU) != "? desconhecido" {
		t.Fatal("an empty reading is unknown, never zero")
	}
	if (Reading{State: ReadingMeasured}).Text(CapacityMemory) != "0Mi" {
		t.Fatal("zero is a measured value")
	}
}

func TestCapacityScope(t *testing.T) {
	if !(CapacityScope{AllNamespaces: true}).Includes("x") || (CapacityScope{}).Includes("x") || !(CapacityScope{Namespaces: []string{"a", "x"}}).Includes("x") {
		t.Fatal("scope membership")
	}
	if _, ok := addChecked(1<<62, 1<<62); ok {
		t.Fatal("overflow is detected")
	}
	if v, ok := addChecked(2, 3); !ok || v != 5 {
		t.Fatal("plain sum")
	}
}

func TestCapacityRoundingNeverOverflows(t *testing.T) {
	for _, tc := range []struct{ value, unit, want int64 }{
		{0, 1000, 0}, {499, 1000, 0}, {500, 1000, 1}, {1499, 1000, 1}, {1500, 1000, 2},
		{math.MaxInt64, nanoPerMilli, math.MaxInt64/nanoPerMilli + 1},
		{math.MaxInt64, bytesPerMi, math.MaxInt64/bytesPerMi + 1},
		{7, 3, 2}, {5, 3, 2}, {4, 3, 1},
	} {
		if got := roundedDiv(tc.value, tc.unit); got != tc.want {
			t.Errorf("roundedDiv(%d, %d) = %d, want %d", tc.value, tc.unit, got, tc.want)
		}
	}
}
