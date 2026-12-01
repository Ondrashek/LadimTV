package main

import (
	"errors"
	"time"
)

// Days=0 preserves the old hourly interval. A weekday (1=Mon ... 7=Sun)
// restricts calendar schedules to that weekday.
type calendarRefresh struct {
	Days    int `json:"days"`
	Hour    int `json:"hour"`
	Weekday int `json:"weekday"`
}

func (c calendarRefresh) validate() error {
	if c.Days < 0 || c.Days > 30 || c.Hour < 0 || c.Hour > 23 || c.Weekday < 0 || c.Weekday > 7 {
		return errors.New("Neplatný kalendář aktualizace")
	}
	return nil
}
func (c calendarRefresh) due(last, now time.Time, hours int) bool {
	if c.Days == 0 {
		return hours > 0 && now.Sub(last) >= time.Duration(hours)*time.Hour
	}
	last = last.In(now.Location())
	today := time.Date(now.Year(), now.Month(), now.Day(), c.Hour, 0, 0, 0, now.Location())
	if now.Before(today) {
		today = today.AddDate(0, 0, -1)
	}
	if c.Weekday > 0 {
		for (int(today.Weekday())+6)%7+1 != c.Weekday {
			today = today.AddDate(0, 0, -1)
		}
	}
	if last.IsZero() {
		return true
	}
	if !last.Before(today) {
		return false
	}
	earliest := time.Date(last.Year(), last.Month(), last.Day(), c.Hour, 0, 0, 0, now.Location()).AddDate(0, 0, c.Days)
	return !today.Before(earliest)
}

// next returns the next eligible attempt (server local time). A due job is
// eligible now; the minute scheduler or another running job may delay it.
func (c calendarRefresh) next(last, now time.Time, hours int) *time.Time {
	if c.Days == 0 && hours <= 0 {
		return nil
	}
	if c.due(last, now, hours) {
		return &now
	}
	if c.Days == 0 {
		t := last.Add(time.Duration(hours) * time.Hour).In(now.Location())
		return &t
	}
	last = last.In(now.Location())
	t := time.Date(last.Year(), last.Month(), last.Day(), c.Hour, 0, 0, 0, now.Location()).AddDate(0, 0, c.Days)
	for t.Before(now) || (c.Weekday > 0 && (int(t.Weekday())+6)%7+1 != c.Weekday) {
		t = t.AddDate(0, 0, 1)
	}
	return &t
}

type refreshScheduleStatus struct {
	Enabled bool       `json:"enabled"`
	Next    *time.Time `json:"next"`
	Due     bool       `json:"due"`
}

func refreshSchedules(s state, now time.Time) map[string]refreshScheduleStatus {
	status := func(enabled bool, c calendarRefresh, last time.Time, hours int) refreshScheduleStatus {
		if !enabled {
			return refreshScheduleStatus{}
		}
		return refreshScheduleStatus{Enabled: true, Next: c.next(last, now, hours), Due: c.due(last, now, hours)}
	}
	return map[string]refreshScheduleStatus{
		"playlist": status(s.Settings.PlaylistURL != "", s.Settings.PlaylistCalendar, s.LastAttempt, s.Settings.RefreshHours),
		"guide":    status(len(s.Settings.Guides) > 0, s.Settings.GuideCalendar, s.LastGuideAttempt, s.Settings.guideInterval()),
		"seznam":   status(s.Settings.Seznam.Enabled, s.Settings.Seznam.Calendar, s.LastSeznamAttempt, s.Settings.Seznam.RefreshHours),
	}
}
