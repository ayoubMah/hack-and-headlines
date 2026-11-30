package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"os"
	"slices"
	"strings"
	"time"
)

type telegramHistory struct {
	SentOn   string               `json:"sent_on"`
	Events   map[string]sentEvent `json:"events"`
	Creators map[string]time.Time `json:"creator_posts,omitempty"`
}

type sentEvent struct {
	Start    time.Time `json:"start"`
	End      time.Time `json:"end"`
	AllDay   bool      `json:"all_day"`
	Date     string    `json:"display_date"`
	SentAt   time.Time `json:"sent_at"`
	Deadline string    `json:"deadline,omitempty"`
}

func (previous sentEvent) sameSchedule(event entry) bool {
	return previous.Start.Equal(event.start) && previous.End.Equal(event.end) && previous.AllDay == event.allDay
}

func (previous sentEvent) changedDate(event entry, zone *time.Location) string {
	date := eventDate(event, zone)
	if previous.Date != date {
		return date + " (was " + previous.Date + ")"
	}
	if !previous.End.Equal(event.end) && !event.end.IsZero() {
		return date + " · ends " + event.end.In(zone).Format("02 Jan, 15:04")
	}
	return date
}

func readTelegramHistory(path, legacy string) (telegramHistory, error) {
	history := telegramHistory{Events: make(map[string]sentEvent)}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		date, err := os.ReadFile(legacy)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return history, fmt.Errorf("read previous Telegram delivery date: %w", err)
		}
		history.SentOn = strings.TrimSpace(string(date))
		return history, nil
	}
	if err != nil {
		return history, fmt.Errorf("read Telegram history: %w", err)
	}
	if err := json.Unmarshal(data, &history); err != nil || history.Events == nil || history.SentOn == "" {
		return history, errors.New("invalid Telegram history")
	}
	return history, nil
}

func (history telegramHistory) save(path string, now time.Time) error {
	for key, event := range history.Events {
		if event.SentAt.Before(now.AddDate(0, 0, -180)) {
			delete(history.Events, key)
		}
	}
	for key, at := range history.Creators {
		if at.Before(now.AddDate(0, 0, -7)) {
			delete(history.Creators, key)
		}
	}
	history.SentOn = now.Format(time.DateOnly)
	data, err := json.Marshal(history)
	if err != nil {
		return err
	}
	if err := writeDigest(path, string(data)+"\n"); err != nil {
		return fmt.Errorf("record Telegram digest: %w", err)
	}
	return nil
}

func (history *telegramHistory) remember(event entry, now time.Time, deadline string) {
	key := normalizeLink(event.link)
	previous := history.Events[key]
	if deadline == "" {
		deadline = previous.Deadline
	}
	history.Events[key] = sentEvent{
		Start: event.start, End: event.end, AllDay: event.allDay,
		Date: eventDate(event, now.Location()), SentAt: now, Deadline: deadline,
	}
}

func (report digest) writeTelegramEvents(output *strings.Builder, history *telegramHistory, shown map[string]bool, section string, limit int, firstEdition bool, groups ...[]entry) {
	type change struct {
		event    entry
		previous sentEvent
	}
	var changes []change
	for _, group := range groups {
		for _, event := range group {
			key := normalizeLink(event.link)
			old, found := history.Events[key]
			if shown[key] || (found && old.sameSchedule(event)) {
				continue
			}
			changes = append(changes, change{event, old})
		}
	}
	slices.SortStableFunc(changes, func(a, b change) int {
		if a.previous.Date == "" && b.previous.Date != "" {
			return 1
		}
		if a.previous.Date != "" && b.previous.Date == "" {
			return -1
		}
		return 0
	})
	if len(changes) == 0 {
		return
	}
	if firstEdition {
		section += " · first tracked edition"
	}
	fmt.Fprintf(output, "\n<b>%s</b>\n", section)
	count := 0
	for _, item := range changes {
		event := item.event
		key := normalizeLink(event.link)
		if shown[key] {
			continue
		}
		date := eventDate(event, report.now.Location())
		label := "New · "
		if item.previous.Date != "" {
			label = "Updated · "
			date = item.previous.changedDate(event, report.now.Location())
		} else if firstEdition {
			label = ""
		}
		fmt.Fprintf(output, "• %s%s · %s", label, date, telegramLink(event))
		var reasons []string
		if event.kind == "hackathon" {
			reasons = append(reasons, "Hackathon")
		}
		if !event.paris && event.location != "" {
			reasons = append(reasons, excerpt(cleanText(event.location), 45))
		}
		if event.interest != "" {
			reasons = append(reasons, event.interest)
		}
		if weekday := event.start.In(report.now.Location()).Weekday(); weekday == time.Saturday || weekday == time.Sunday {
			reasons = append(reasons, weekday.String())
		}
		if len(reasons) > 0 {
			fmt.Fprintf(output, " · %s", html.EscapeString(strings.Join(reasons, " · ")))
		}
		output.WriteByte('\n')
		history.remember(event, report.now, "")
		shown[key] = true
		count++
		if count == limit {
			break
		}
	}
}
