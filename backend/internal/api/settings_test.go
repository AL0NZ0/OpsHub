package api

import (
	"testing"

	"opshub/internal/config"
)

func TestAlertRetentionValidationAndDefault(t *testing.T) {
	for _, tc := range []struct {
		in   int
		want bool
	}{
		{-1, false}, {0, false}, {1, true}, {15, true}, {30, true}, {3650, true}, {3651, false},
	} {
		if got, ok := normalizeAlertRetentionDays(tc.in); ok != tc.want || (ok && got != tc.in) {
			t.Fatalf("normalize(%d) = %d,%v; want valid=%v", tc.in, got, ok, tc.want)
		}
	}
	s := &Server{cfg: &config.Config{}}
	if got := s.defaultRetentionDays(); got != 30 {
		t.Fatalf("default retention = %d, want 30", got)
	}
	s.cfg.AlertRetentionDays = 15
	if got := s.defaultRetentionDays(); got != 15 {
		t.Fatalf("configured retention = %d, want 15", got)
	}
}
