package sla_test

import (
	"testing"
	"time"

	"opsflow/internal/model"
	"opsflow/internal/sla"
)

var (
	// wednesday is a normal working day.
	wednesday = time.Date(2026, 6, 17, 9, 0, 0, 0, time.UTC)
	friday    = time.Date(2026, 6, 19, 16, 0, 0, 0, time.UTC)
	site      = model.Site{ID: "SITE-A", OpenHour: 8, ShutHour: 18, Warehouse: "WH-A"}
)

func demoCalendar() *sla.Calendar {
	return sla.NewCalendar([]model.Holiday{
		{Date: "2026-06-18", Name: "plant shutdown", IsWorkday: false},
		{Date: "2026-06-20", Name: "make up shift", IsWorkday: true},
	})
}

func TestIsWorkdayUsesCalendarExceptions(t *testing.T) {
	cal := demoCalendar()
	cases := []struct {
		day  time.Time
		want bool
	}{
		{wednesday, true},
		{time.Date(2026, 6, 18, 10, 0, 0, 0, time.UTC), false},
		{time.Date(2026, 6, 20, 10, 0, 0, 0, time.UTC), true},
		{time.Date(2026, 6, 21, 10, 0, 0, 0, time.UTC), false},
		{time.Date(2026, 6, 22, 10, 0, 0, 0, time.UTC), true},
	}
	for _, tc := range cases {
		if got := cal.IsWorkday(tc.day); got != tc.want {
			t.Errorf("IsWorkday(%s) = %t, want %t", tc.day.Format("2006-01-02 Mon"), got, tc.want)
		}
	}
}

func TestNextWorkdaySkipsClosedDays(t *testing.T) {
	cal := demoCalendar()
	got := cal.NextWorkday(wednesday)
	want := time.Date(2026, 6, 19, 0, 0, 0, 0, time.UTC)
	if !got.Equal(want) {
		t.Fatalf("next workday after wednesday = %s, want %s", got, want)
	}
}

func TestWorkdaysBetweenCountsHalfOpenRange(t *testing.T) {
	cal := demoCalendar()
	from := time.Date(2026, 6, 17, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 6, 23, 0, 0, 0, 0, time.UTC)
	// 17 yes, 18 shutdown, 19 yes, 20 make up shift, 21 sunday, 22 yes.
	if got := cal.WorkdaysBetween(from, to); got != 4 {
		t.Fatalf("workdays between = %d, want 4", got)
	}
}

func TestAddWorkingHoursStaysInsideStaffedWindow(t *testing.T) {
	cal := sla.NewCalendar(nil)

	cases := []struct {
		name  string
		start time.Time
		hours int
		want  time.Time
	}{
		{
			name:  "same day",
			start: wednesday,
			hours: 4,
			want:  time.Date(2026, 6, 17, 13, 0, 0, 0, time.UTC),
		},
		{
			name:  "rolls into the next day",
			start: wednesday,
			hours: 10,
			want:  time.Date(2026, 6, 18, 9, 0, 0, 0, time.UTC),
		},
		{
			name:  "skips the weekend",
			start: friday,
			hours: 4,
			want:  time.Date(2026, 6, 22, 10, 0, 0, 0, time.UTC),
		},
		{
			name:  "before opening hours",
			start: time.Date(2026, 6, 17, 5, 0, 0, 0, time.UTC),
			hours: 1,
			want:  time.Date(2026, 6, 17, 9, 0, 0, 0, time.UTC),
		},
		{
			name:  "after closing hours",
			start: time.Date(2026, 6, 17, 20, 0, 0, 0, time.UTC),
			hours: 2,
			want:  time.Date(2026, 6, 18, 10, 0, 0, 0, time.UTC),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := cal.AddWorkingHours(site, tc.start, tc.hours); !got.Equal(tc.want) {
				t.Fatalf("add %d working hours to %s = %s, want %s", tc.hours, tc.start, got, tc.want)
			}
		})
	}
}

func TestWorkingMinutesBetweenIgnoresClosedTime(t *testing.T) {
	cal := sla.NewCalendar(nil)

	if got := cal.WorkingMinutesBetween(site, wednesday, wednesday.Add(4*time.Hour)); got != 240 {
		t.Fatalf("same day minutes = %d, want 240", got)
	}
	// Friday 16:00 to Monday 10:00 is 2 staffed hours on friday plus 2 on monday.
	monday := time.Date(2026, 6, 22, 10, 0, 0, 0, time.UTC)
	if got := cal.WorkingMinutesBetween(site, friday, monday); got != 240 {
		t.Fatalf("across weekend minutes = %d, want 240", got)
	}
	if got := cal.WorkingMinutesBetween(site, monday, friday); got != 0 {
		t.Fatalf("reversed range minutes = %d, want 0", got)
	}
}

func TestResponseWindowPerPriority(t *testing.T) {
	policy := sla.DefaultPolicy()
	want := map[model.Priority]int{
		model.PriorityCritical: 4,
		model.PriorityHigh:     8,
		model.PriorityNormal:   24,
		model.PriorityLow:      48,
	}
	for priority, hours := range want {
		got, err := policy.ResponseWindow(priority)
		if err != nil {
			t.Fatalf("response window %s: %v", priority, err)
		}
		if got != hours {
			t.Fatalf("response window %s = %d, want %d", priority, got, hours)
		}
	}
	if _, err := policy.ResponseWindow(model.Priority("urgent")); err == nil {
		t.Fatal("unknown priority: want error, got nil")
	}
}

func TestEvaluateClassifiesHealth(t *testing.T) {
	cal := sla.NewCalendar(nil)
	policy := sla.DefaultPolicy()

	newOrder := func() *model.WorkOrder {
		wo := model.NewWorkOrder("WO-1", "job", "SITE-A", "", model.PriorityCritical, wednesday)
		wo.ScheduledAt = wednesday
		wo.Status = model.StatusInProgress
		return wo
	}

	cases := []struct {
		name string
		now  time.Time
		want sla.Health
	}{
		{"fresh", wednesday, sla.HealthOnTrack},
		{"close to the deadline", wednesday.Add(3 * time.Hour), sla.HealthAtRisk},
		{"past the deadline", wednesday.Add(5 * time.Hour), sla.HealthBreach},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := policy.Evaluate(cal, site, newOrder(), tc.now)
			if err != nil {
				t.Fatalf("evaluate: %v", err)
			}
			if got.Health != tc.want {
				t.Fatalf("health = %q, want %q", got.Health, tc.want)
			}
			wantDeadline := time.Date(2026, 6, 17, 13, 0, 0, 0, time.UTC)
			if !got.Deadline.Equal(wantDeadline) {
				t.Fatalf("deadline = %s, want %s", got.Deadline, wantDeadline)
			}
		})
	}
}

func TestEvaluatePausesTheClockForBlockedTime(t *testing.T) {
	cal := sla.NewCalendar(nil)
	policy := sla.DefaultPolicy()

	wo := model.NewWorkOrder("WO-1", "job", "SITE-A", "", model.PriorityCritical, wednesday)
	wo.ScheduledAt = wednesday
	wo.Status = model.StatusInProgress
	wo.BlockedMinutes = 90

	got, err := policy.Evaluate(cal, site, wo, wednesday)
	if err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	want := time.Date(2026, 6, 17, 14, 30, 0, 0, time.UTC)
	if !got.Deadline.Equal(want) {
		t.Fatalf("deadline = %s, want %s", got.Deadline, want)
	}
	if got.PausedMinutes != 90 {
		t.Fatalf("paused minutes = %d, want 90", got.PausedMinutes)
	}
}

func TestEvaluateCompletedOrders(t *testing.T) {
	cal := sla.NewCalendar(nil)
	policy := sla.DefaultPolicy()

	inTime := model.NewWorkOrder("WO-1", "job", "SITE-A", "", model.PriorityCritical, wednesday)
	inTime.ScheduledAt = wednesday
	inTime.Status = model.StatusCompleted
	inTime.CompletedAt = wednesday.Add(2 * time.Hour)

	got, err := policy.Evaluate(cal, site, inTime, wednesday.Add(48*time.Hour))
	if err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	if got.Health != sla.HealthDone {
		t.Fatalf("health = %q, want met", got.Health)
	}

	late := inTime.Clone()
	late.CompletedAt = wednesday.Add(6 * time.Hour)
	got, err = policy.Evaluate(cal, site, late, wednesday.Add(48*time.Hour))
	if err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	if got.Health != sla.HealthBreach {
		t.Fatalf("health = %q, want breached", got.Health)
	}
}

func TestClosedSiteHasNoStaffedTime(t *testing.T) {
	cal := sla.NewCalendar(nil)
	closed := model.Site{ID: "SITE-Z", OpenHour: 9, ShutHour: 9}
	if got := closed.OpenHours(); got != 0 {
		t.Fatalf("open hours = %d, want 0", got)
	}
	if got := cal.AddWorkingHours(closed, wednesday, 5); !got.Equal(wednesday) {
		t.Fatalf("add working hours on a closed site = %s, want %s", got, wednesday)
	}
	if got := cal.WorkingMinutesBetween(closed, wednesday, friday); got != 0 {
		t.Fatalf("working minutes on a closed site = %d, want 0", got)
	}
}
