package partsize

import "testing"

func TestAuto(t *testing.T) {
	const (
		mib = 1024 * 1024
		gib = 1024 * mib
		tib = 1024 * gib
	)
	cases := []struct {
		name string
		size int64
		want int64
	}{
		{"unknown zero", 0, 256 * mib},
		{"unknown negative", -1, 256 * mib},
		{"small rounds up to minimum", 1 * mib, 64 * mib},
		{"5.6GB stays at minimum", 6012954214, 64 * mib},
		{"700GiB scales past the minimum", 700 * gib, (700*gib + 9499) / 9500},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Auto(tc.size); got != tc.want {
				t.Errorf("Auto(%d) = %d; want %d", tc.size, got, tc.want)
			}
		})
	}

	// 5 TiB must scale up so part count stays under the cap.
	huge := int64(5) * tib
	got := Auto(huge)
	if parts := huge / got; parts > 9500 {
		t.Errorf("Auto(5TiB) = %d gives %d parts; want <= 9500", got, parts)
	}
	if got < 64*mib || got > 5*gib {
		t.Errorf("Auto(5TiB) = %d; want 64MiB..5GiB", got)
	}
}
