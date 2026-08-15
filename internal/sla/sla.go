// Package sla turns the maintenance calendar into service level deadlines.
//
// The SLA clock only runs on working days, inside the staffed hours of the
// site, and it is paused for the time a work order spent blocked.
package sla

import (
	"fmt"
	"time"

	"opsflow/internal/model"
)

const dateLayout = "2006-01-02"

// maxCalendarScan bounds the day-by-day scan so a misconfigured site can never
// spin forever.
const maxCalendarScan = 400

// Calendar answers working day questions for a fixed holiday table.
type Calendar struct {
	exceptions map[string]model.Holiday
}

// NewCalendar builds a calendar from the registered holiday rows.
func NewCalendar(holidays []model.Holiday) *Calendar {
	exceptions := make(map[string]model.Holiday, len(holidays))
	for _, h := range holidays {
		exceptions[h.Date] = h
	}
	return &Calendar{exceptions: exceptions}
}

// IsWorkday reports whether field crews are staffed on the day of t.
//
// Registered calendar exceptions win over the weekday default, which lets the
// table describe both public holidays and make-up working weekends.
func (c *Calendar) IsWorkday(t time.Time) bool {
	if h, ok := c.exceptions[t.Format(dateLayout)]; ok {
		return h.IsWorkday
	}
	switch t.Weekday() {
	case time.Saturday, time.Sunday:
		return false
	default:
		return true
	}
}

// NextWorkday returns the start of the first working day strictly after t.
func (c *Calendar) NextWorkday(t time.Time) time.Time {
	cur := startOfDay(t).AddDate(0, 0, 1)
	for i := 0; i < maxCalendarScan; i++ {
		if c.IsWorkday(cur) {
			return cur
		}
		cur = cur.AddDate(0, 0, 1)
	}
	return cur
}

// WorkdaysBetween counts the working days in the half open range [from, to).
func (c *Calendar) WorkdaysBetween(from, to time.Time) int {
	cur := startOfDay(from)
	end := startOfDay(to)
	days := 0
	for i := 0; i < maxCalendarScan && cur.Before(end); i++ {
		if c.IsWorkday(cur) {
			days++
		}
		cur = cur.AddDate(0, 0, 1)
	}
	return days
}

// AddWorkingMinutes advances start by minutes of staffed time at site.
//
// Time outside the staffed window and time on non working days does not count,
// so the returned instant always falls inside a staffed window.
func (c *Calendar) AddWorkingMinutes(site model.Site, start time.Time, minutes int) time.Time {
	if site.OpenHours() <= 0 {
		return start
	}
	cur := c.align(site, start)
	if minutes <= 0 {
		return cur
	}
	remaining := minutes
	for i := 0; i < maxCalendarScan; i++ {
		shut := atHour(cur, site.ShutHour)
		available := int(shut.Sub(cur).Minutes())
		if available >= remaining {
			return cur.Add(time.Duration(remaining) * time.Minute)
		}
		remaining -= available
		cur = c.align(site, shut)
	}
	return cur
}

// AddWorkingHours advances start by hours of staffed time at site.
func (c *Calendar) AddWorkingHours(site model.Site, start time.Time, hours int) time.Time {
	return c.AddWorkingMinutes(site, start, hours*60)
}

// WorkingMinutesBetween returns the staffed minutes between from and to.
func (c *Calendar) WorkingMinutesBetween(site model.Site, from, to time.Time) int {
	if site.OpenHours() <= 0 || !to.After(from) {
		return 0
	}
	cur := c.align(site, from)
	total := 0
	for i := 0; i < maxCalendarScan && cur.Before(to); i++ {
		shut := atHour(cur, site.ShutHour)
		end := shut
		if to.Before(end) {
			end = to
		}
		if end.After(cur) {
			total += int(end.Sub(cur).Minutes())
		}
		cur = c.align(site, shut)
	}
	return total
}

// align moves t forward to the next instant inside a staffed window.
func (c *Calendar) align(site model.Site, t time.Time) time.Time {
	cur := t
	for i := 0; i < maxCalendarScan; i++ {
		if !c.IsWorkday(cur) {
			cur = startOfDay(cur).AddDate(0, 0, 1)
			continue
		}
		open := atHour(cur, site.OpenHour)
		shut := atHour(cur, site.ShutHour)
		if cur.Before(open) {
			return open
		}
		if !cur.Before(shut) {
			cur = startOfDay(cur).AddDate(0, 0, 1)
			continue
		}
		return cur
	}
	return cur
}

// Policy maps priorities to the promised response window.
type Policy struct {
	ResponseHours map[model.Priority]int
	// AtRiskMinutes is the amount of remaining staffed time below which a work
	// order is reported as at risk.
	AtRiskMinutes int
}

// DefaultPolicy returns the shipped response windows.
func DefaultPolicy() Policy {
	return Policy{
		ResponseHours: map[model.Priority]int{
			model.PriorityCritical: 4,
			model.PriorityHigh:     8,
			model.PriorityNormal:   24,
			model.PriorityLow:      48,
		},
		AtRiskMinutes: 120,
	}
}

// ResponseWindow returns the promised staffed hours for priority.
func (p Policy) ResponseWindow(priority model.Priority) (int, error) {
	hours, ok := p.ResponseHours[priority]
	if !ok {
		return 0, fmt.Errorf("sla: no response window for priority %q", priority)
	}
	return hours, nil
}

// Health classifies how a work order sits against its deadline.
type Health string

// SLA health values.
const (
	HealthOnTrack Health = "on_track"
	HealthAtRisk  Health = "at_risk"
	HealthBreach  Health = "breached"
	HealthDone    Health = "met"
)

// Assessment is the SLA outcome of a single work order.
type Assessment struct {
	WorkOrderID      string    `json:"work_order_id"`
	Priority         string    `json:"priority"`
	Start            time.Time `json:"start"`
	Deadline         time.Time `json:"deadline"`
	Health           Health    `json:"health"`
	RemainingMinutes int       `json:"remaining_minutes"`
	PausedMinutes    int       `json:"paused_minutes"`
}

// Evaluate computes the deadline and health of wo at now.
//
// The clock starts at the scheduled time when one is set, otherwise at
// creation time, and it is extended by the minutes the order spent blocked.
func (p Policy) Evaluate(cal *Calendar, site model.Site, wo *model.WorkOrder, now time.Time) (Assessment, error) {
	hours, err := p.ResponseWindow(wo.Priority)
	if err != nil {
		return Assessment{}, err
	}
	start := wo.ScheduledAt
	if start.IsZero() {
		start = wo.CreatedAt
	}
	deadline := cal.AddWorkingMinutes(site, start, hours*60+wo.BlockedMinutes)

	assessment := Assessment{
		WorkOrderID:   wo.ID,
		Priority:      string(wo.Priority),
		Start:         start,
		Deadline:      deadline,
		PausedMinutes: wo.BlockedMinutes,
	}

	if wo.Status == model.StatusCompleted && !wo.CompletedAt.IsZero() {
		assessment.RemainingMinutes = int(deadline.Sub(wo.CompletedAt).Minutes())
		if wo.CompletedAt.After(deadline) {
			assessment.Health = HealthBreach
		} else {
			assessment.Health = HealthDone
		}
		return assessment, nil
	}

	remaining := cal.WorkingMinutesBetween(site, now, deadline)
	assessment.RemainingMinutes = remaining
	switch {
	case !now.Before(deadline):
		assessment.Health = HealthBreach
	case remaining <= p.AtRiskMinutes:
		assessment.Health = HealthAtRisk
	default:
		assessment.Health = HealthOnTrack
	}
	return assessment, nil
}

func startOfDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

func atHour(t time.Time, hour int) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), hour, 0, 0, 0, t.Location())
}
