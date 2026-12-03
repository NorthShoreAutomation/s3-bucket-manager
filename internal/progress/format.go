package progress

import (
	"fmt"
	"time"
)

// FormatRate formats bytes/s into a human-readable string like "12.3 MiB/s", in
// binary units like the sizes it is shown with.
// Zero and negative values render as "—/s".
func FormatRate(bps float64) string {
	if bps <= 0 {
		return "—/s"
	}
	const (
		kb = 1 << 10
		mb = 1 << 20
		gb = 1 << 30
	)
	switch {
	case bps >= gb:
		return fmt.Sprintf("%.1f GiB/s", bps/gb)
	case bps >= mb:
		return fmt.Sprintf("%.1f MiB/s", bps/mb)
	case bps >= kb:
		return fmt.Sprintf("%.1f KiB/s", bps/kb)
	default:
		return fmt.Sprintf("%.0f B/s", bps)
	}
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
