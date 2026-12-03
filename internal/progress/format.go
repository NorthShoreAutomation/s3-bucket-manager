package progress

import (
	"fmt"
	"math"
	"time"
)

// FormatBytes is a byte count in binary units, "512 B" or "54.1 MiB" up
// to TiB. It divides by 1024, so the units are KiB, MiB, GiB and TiB: a
// "MB" would read as the 4.9% smaller decimal megabyte. It is the one
// size format of the TUI and the CLI.
func FormatBytes(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	return scaled(float64(n))
}

// FormatRate is bytes/s in the units of FormatBytes, such as
// "12.3 MiB/s". Zero and negative values render as "—/s".
func FormatRate(bps float64) string {
	if bps <= 0 {
		return "—/s"
	}
	if math.Round(bps) < 1024 {
		return fmt.Sprintf("%.0f B/s", bps)
	}
	return scaled(bps) + "/s"
}

// scaled is v (at least 1024) in the largest binary unit that keeps it
// at 1 or more, to one decimal. The unit is chosen after rounding, so a
// value just under a boundary reads "1.0 MiB", not "1024.0 KiB".
func scaled(v float64) string {
	units := []string{"KiB", "MiB", "GiB", "TiB"}
	for i, unit := range units {
		v /= 1024
		if math.Round(v*10)/10 < 1024 || i == len(units)-1 {
			return fmt.Sprintf("%.1f %s", v, unit)
		}
	}
	return ""
}

// FormatDuration renders a duration as "1h23m", "4m12s", or "45s".
// Negative durations render as "0s".
func FormatDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	d = d.Round(time.Second)
	h := d / time.Hour
	d -= h * time.Hour
	m := d / time.Minute
	d -= m * time.Minute
	s := d / time.Second
	if h > 0 {
		return fmt.Sprintf("%dh%02dm", h, m)
	}
	if m > 0 {
		return fmt.Sprintf("%dm%02ds", m, s)
	}
	return fmt.Sprintf("%ds", s)
}
