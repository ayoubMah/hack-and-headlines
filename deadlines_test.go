package main

import (
	"encoding/json"
	"testing"
	"time"
)

func TestOrganizerDeadlineUsesExplicitDates(t *testing.T) {
	zone := time.FixedZone("CET", 3600)
	now := time.Date(2026, time.November, 30, 8, 0, 0, 0, zone)
	event := entry{link: "https://lu.ma/hack-test?utm_source=example", start: now.AddDate(0, 0, 5)}
	for _, test := range []struct {
		name, description, want string
		wantDue                 bool
	}{
		{"English date", "Details above.\n⏳ Registration Deadline: December 2nd, 2026.", "2026-12-02", true},
		{"French date", "Date limite de candidature : mercredi 2 décembre à 23h59 CET", "2026-12-02T22:59:00Z", true},
		{"ISO timestamp", "Apply by 2026-12-03T06:59:00Z", "2026-12-03T06:59:00Z", true},
		{"over 72 hours", "Applications close on 3 December 2026 at 12:00 CET", "2026-12-03T11:00:00Z", false},
		{"past", "Registration deadline: November 29", "2026-11-29", false},
		{"review date", "We review applications on November 30. Apply early!", "", false},
		{"conflicting dates", "Registration closes December 1\nApply by December 2", "", false},
		{"invalid date", "Registration deadline: November 31, 2026", "", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			data, err := json.Marshal(map[string]string{"@type": "Event", "url": "https://luma.com/hack-test", "description": test.description})
			if err != nil {
				t.Fatal(err)
			}
			body := []byte(`<script type="application/ld+json">` + string(data) + `</script>`)
			alert := organizerDeadline(body, event, zone)
			if test.want == "" {
				if !alert.at.IsZero() {
					t.Fatalf("accepted a non-deadline %s", alert.key())
				}
				return
			}
			if alert.key() != test.want || alert.due(now) != test.wantDue {
				t.Errorf("got %q and due %v, want %q and due %v", alert.key(), alert.due(now), test.want, test.wantDue)
			}
		})
	}
}

func TestEventRankingUsesTopicsAndAvoidsMisreadingGo(t *testing.T) {
	now := time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC)
	start := now.AddDate(0, 0, 5)
	programming, interest := rankEvent(entry{title: "Cloud Workshop", topics: []string{"Go", "Kubernetes"}, start: start}, now)
	generic, noInterest := rankEvent(entry{title: "Ready to go", detail: "Go to the venue next Saturday", start: start}, now)
	if programming <= generic || interest != "Go" || noInterest != "" {
		t.Errorf("unexpected ranking and labels: %d %q, %d %q", programming, interest, generic, noInterest)
	}
}
