package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTelegramDeliveryRetriesAndSendsOncePerDay(t *testing.T) {
	directory := t.TempDir()
	now := time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC)
	failed := errors.New("Telegram unavailable")
	if err := sendTelegramOnce(directory, digest{now: now}, func(string) error { return failed }); !errors.Is(err, failed) {
		t.Fatalf("delivery error = %v, want %v", err, failed)
	}

	calls := 0
	send := func(string) error { calls++; return nil }
	for _, at := range []time.Time{now, now.Add(time.Hour), now.AddDate(0, 0, 1)} {
		if err := sendTelegramOnce(directory, digest{now: at}, send); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 2 {
		t.Fatalf("sent %d messages, want one on each date", calls)
	}
}

func TestTelegramUpgradeHonorsPreviousDeliveryDate(t *testing.T) {
	directory := t.TempDir()
	now := time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC)
	if err := os.WriteFile(filepath.Join(directory, "telegram-sent-date"), []byte("2026-11-30\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := sendTelegramOnce(directory, digest{now: now}, func(string) error { t.Fatal("sent a duplicate on upgrade"); return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestTelegramMessageEscapesLinksAndStaysShort(t *testing.T) {
	now := time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC)
	first := entry{title: "A < B & C", link: "https://example.com/?a=x&b=y", start: now, allDay: true}
	second := entry{title: "Another listing", link: "https://example.com/2", start: now, allDay: true}
	third := entry{title: "A third listing", link: "https://example.com/3", start: now, allDay: true}
	later := entry{title: "Extra listing", link: "https://example.com/extra", start: now, allDay: true}
	report := digest{
		now:              now,
		parisHackathons:  []entry{first, second, third, later},
		europeHackathons: []entry{{link: "https://example.com/4", title: "Europe 1", start: now}, {link: "https://example.com/5", title: "Europe 2", start: now}, later},
		news:             []entry{first, first, first, later},
	}
	message := report.telegram(&telegramHistory{Events: make(map[string]sentEvent)})
	if strings.Contains(message, later.title) || strings.Count(message, "<a href=") != 8 {
		t.Fatalf("unexpected item count:\n%s", message)
	}
	if !strings.Contains(message, `<a href="https://example.com/?a=x&amp;b=y">A &lt; B &amp; C</a>`) {
		t.Fatalf("link or title was not escaped:\n%s", message)
	}
}

func TestTelegramPinsDeadlineAndReportsOnlyNewOrRescheduledEvents(t *testing.T) {
	now := time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC)
	changed := entry{title: "Go workshop", link: "https://luma.com/go-workshop", start: now.AddDate(0, 0, 3), allDay: true, paris: true, interest: "Go"}
	unchanged := entry{title: "Already sent", link: "https://example.com/already", start: changed.start, allDay: true, paris: true}
	urgent := entry{title: "Urgent hackathon", link: "https://luma.com/urgent", start: changed.start, allDay: true, paris: true}
	fresh := entry{title: "New listing", link: "https://example.com/fresh", start: changed.start, allDay: true, paris: true}
	history := &telegramHistory{Events: make(map[string]sentEvent)}
	old := changed
	old.link = "https://lu.ma/go-workshop?tk=123"
	old.start = old.start.AddDate(0, 0, -1)
	history.remember(old, now, "")
	history.remember(unchanged, now, "")
	report := digest{
		now:         now,
		parisEvents: []entry{fresh, changed, unchanged, urgent},
		deadlines:   []deadlineAlert{{event: urgent, at: day(now).AddDate(0, 0, 1), dateOnly: true}},
	}
	message := report.telegram(history)
	for _, wanted := range []string{"Apply by 01 Dec", "Updated · 03 Dec (was 02 Dec)", "New listing", "· Go"} {
		if !strings.Contains(message, wanted) {
			t.Errorf("missing %q in %s", wanted, message)
		}
	}
	if strings.Contains(message, unchanged.title) || strings.Count(message, urgent.title) != 1 || strings.Index(message, "Updated") < strings.Index(message, "Apply by") || strings.Index(message, "Updated") > strings.Index(message, "New listing") {
		t.Fatalf("unexpected order or a duplicate:\n%s", message)
	}
	if repeat := report.telegram(history); !strings.Contains(repeat, "No new or rescheduled events") || strings.Contains(repeat, urgent.title) {
		t.Fatalf("repeated event or alert:\n%s", repeat)
	}
}
