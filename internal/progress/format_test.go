package progress

import (
	"testing"
	"time"
)

func TestFormatRate(t *testing.T) {
	tests := []struct {
		name string
		bps  float64
		want string
	}{
		{"zero", 0, "—/s"},
		{"negative", -1, "—/s"},
		{"bytes", 512, "512 B/s"},
		{"kibibytes", 2048, "2.0 KiB/s"},
		{"mebibytes", 5 * (1 << 20), "5.0 MiB/s"},
		{"gibibytes", 3 * (1 << 30), "3.0 GiB/s"},
		{"tebibytes", 2 * (1 << 40), "2.0 TiB/s"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := FormatRate(tc.bps); got != tc.want {
				t.Errorf("FormatRate(%v) = %q, want %q", tc.bps, got, tc.want)
			}
		})
	}
}

func TestFormatDuration(t *testing.T) {
	tests := []struct {
		name string
		d    time.Duration
		want string
	}{
		{"zero", 0, "0s"},
		{"negative", -1 * time.Second, "0s"},
		{"seconds", 45 * time.Second, "45s"},
		{"minutes", 4*time.Minute + 12*time.Second, "4m12s"},
		{"hours", 1*time.Hour + 23*time.Minute, "1h23m"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := FormatDuration(tc.d); got != tc.want {
				t.Errorf("FormatDuration(%v) = %q, want %q", tc.d, got, tc.want)
			}
		})
	}
}

// Sizes divide by 1024, so they carry the binary (IEC) unit names, up to
// TiB.
func TestFormatBytes(t *testing.T) {
	for _, c := range []struct {
		bytes int64
		want  string
	}{
		{0, "0 B"},
		{1023, "1023 B"},
		{1024, "1.0 KiB"},
		{54 * 1024 * 1024, "54.0 MiB"},
		{3 << 30, "3.0 GiB"},
		{2 << 40, "2.0 TiB"},
		{3 << 50, "3072.0 TiB"},
	} {
		if got := FormatBytes(c.bytes); got != c.want {
			t.Errorf("FormatBytes(%d) = %q, want %q", c.bytes, got, c.want)
		}
	}
}

// The unit is chosen after rounding, so a value just under a boundary
// reads "1.0 MiB", never "1024.0 KiB".
func TestFormatUnitBoundaries(t *testing.T) {
	for n, want := range map[int64]string{
		1023:           "1023 B",
		1024:           "1.0 KiB",
		1<<20 - 1:      "1.0 MiB",
		1<<20 - 52:     "1023.9 KiB",
		1 << 20:        "1.0 MiB",
		1<<30 - 1:      "1.0 GiB",
		1 << 30:        "1.0 GiB",
		1<<40 - 1:      "1.0 TiB",
		1 << 40:        "1.0 TiB",
		1<<50 - 1:      "1024.0 TiB",
		1023*1<<40 + 1: "1023.0 TiB",
	} {
		if got := FormatBytes(n); got != want {
			t.Errorf("FormatBytes(%d) = %q, want %q", n, got, want)
		}
	}
	for bps, want := range map[float64]string{
		1023.4:          "1023 B/s",
		1023.6:          "1.0 KiB/s",
		1<<20 - 1:       "1.0 MiB/s",
		1<<30 - 1:       "1.0 GiB/s",
		1048575.0 - 100: "1023.9 KiB/s",
	} {
		if got := FormatRate(bps); got != want {
			t.Errorf("FormatRate(%v) = %q, want %q", bps, got, want)
		}
	}
}
