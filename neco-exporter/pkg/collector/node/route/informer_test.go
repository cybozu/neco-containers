package route

import (
	"errors"
	"testing"
	"time"
)

var t0 = time.Date(2026, 11, 19, 19, 34, 0, 0, time.UTC)

func TestDumpSchedule(t *testing.T) {
	var s dumpSchedule
	expectNext := func(want time.Time) {
		t.Helper()
		if got := s.nextDumpAt(); !got.Equal(want) {
			t.Errorf("nextDumpAt() = %v, want %v", got, want)
		}
	}

	// Without notifications, the table is dumped periodically.
	s.recordDump(nil, t0)
	expectNext(t0.Add(resyncInterval))

	// A notification schedules a dump a second after the previous one.
	s.recordNotification(false, t0.Add(time.Second))
	expectNext(t0.Add(dumpInterval))

	// The first notification of a default route is kept.
	defaultAt := t0.Add(2 * time.Second)
	s.recordNotification(true, defaultAt)
	expectNext(t0.Add(dumpInterval))
	s.recordNotification(true, t0.Add(3*time.Second))
	if !s.notifiedAt.Equal(defaultAt) {
		t.Errorf("notifiedAt = %v, want %v", s.notifiedAt, defaultAt)
	}

	// A failed dump is retried in a second, and keeps the notifications for the next dump.
	t1 := t0.Add(4 * time.Second)
	s.recordDump(errors.New("interrupted"), t1)
	expectNext(t1.Add(dumpInterval))
	if !s.notifiedAt.Equal(defaultAt) {
		t.Errorf("notifiedAt = %v after a failed dump, want %v", s.notifiedAt, defaultAt)
	}

	// A successful dump resets them.
	t2 := t1.Add(dumpInterval)
	s.recordDump(nil, t2)
	expectNext(t2.Add(resyncInterval))
	if !s.notifiedAt.IsZero() {
		t.Errorf("notifiedAt = %v after a dump, want zero", s.notifiedAt)
	}
}
