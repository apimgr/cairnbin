package schedule

import (
	"testing"
	"time"
)

func TestManualScheduleNeverRunsAutomatically(t *testing.T) {
	schedule, err := ParseSchedule("@manual")
	if err != nil {
		t.Fatalf("ParseSchedule: %v", err)
	}
	if got := schedule.Next(time.Now()); !got.IsZero() {
		t.Fatalf("manual schedule next run = %s, want zero", got)
	}
	if got := schedule.String(); got != "@manual" {
		t.Fatalf("manual schedule string = %q", got)
	}
}
