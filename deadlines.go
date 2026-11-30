package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

type deadlineAlert struct {
	event    entry
	at       time.Time
	dateOnly bool
}

func (alert deadlineAlert) label(zone *time.Location) string {
	if alert.dateOnly {
		return "Apply by " + alert.at.Format("02 Jan")
	}
	return "Apply by " + alert.at.In(zone).Format("02 Jan, 15:04 MST")
}

func (alert deadlineAlert) key() string {
	if alert.dateOnly {
		return alert.at.Format(time.DateOnly)
	}
	return alert.at.UTC().Format(time.RFC3339)
}

func (alert deadlineAlert) due(now time.Time) bool {
	if alert.dateOnly {
		today := day(now)
		return !alert.at.Before(today) && alert.at.Before(today.AddDate(0, 0, 3))
	}
	return !alert.at.Before(now) && !alert.at.After(now.Add(72*time.Hour))
}

func upcomingDeadlines(now time.Time, hackathons []entry) ([]deadlineAlert, int) {
	var supported []entry
	for _, event := range hackathons {
		if lumaPage(event.link) != "" {
			supported = append(supported, event)
		}
	}
	candidates := selectEvents(supported, now.Location(), make(map[string]bool), 24)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	client := &http.Client{CheckRedirect: func(request *http.Request, via []*http.Request) error {
		if lumaPage(request.URL.String()) == "" || len(via) > 2 {
			return http.ErrUseLastResponse
		}
		return nil
	}}
	type check struct {
		alert   deadlineAlert
		fetched bool
	}
	checks := make([]check, len(candidates))
	var workers sync.WaitGroup
	for index, event := range candidates {
		workers.Add(1)
		go func() {
			defer workers.Done()
			request, err := http.NewRequestWithContext(ctx, http.MethodGet, lumaPage(event.link), nil)
			if err != nil {
				return
			}
			request.Header.Set("User-Agent", "TechDigest/1.0 (personal digest)")
			response, err := client.Do(request)
			if err != nil {
				return
			}
			defer response.Body.Close()
			if response.StatusCode != http.StatusOK {
				return
			}
			const maxBytes = 2 << 20
			body, err := io.ReadAll(io.LimitReader(response.Body, maxBytes+1))
			if err != nil || len(body) > maxBytes {
				return
			}
			checks[index] = check{alert: organizerDeadline(body, event, now.Location()), fetched: true}
		}()
	}
	workers.Wait()
	failed := 0
	var alerts []deadlineAlert
	for _, check := range checks {
		if !check.fetched {
			failed++
		} else if check.alert.due(now) {
			alerts = append(alerts, check.alert)
		}
	}
	slices.SortStableFunc(alerts, func(a, b deadlineAlert) int { return a.at.Compare(b.at) })
	return alerts, failed
}

var lumaSlug = regexp.MustCompile(`^[a-zA-Z0-9-]+$`)

func lumaPage(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.User != nil || parsed.Port() != "" || parsed.Scheme != "https" {
		return ""
	}
	if host := strings.ToLower(parsed.Hostname()); host != "luma.com" && host != "lu.ma" && host != "www.luma.com" {
		return ""
	}
	slug := strings.Trim(parsed.Path, "/")
	if !lumaSlug.MatchString(slug) {
		return ""
	}
	return "https://luma.com/" + slug
}

var eventJSON = regexp.MustCompile(`(?is)<script\b[^>]*\btype=["']application/ld\+json["'][^>]*>(.*?)</script>`)

func organizerDeadline(body []byte, event entry, zone *time.Location) deadlineAlert {
	for _, match := range eventJSON.FindAllSubmatch(body, -1) {
		var listing struct {
			Type        string `json:"@type"`
			URL         string `json:"url"`
			Status      string `json:"eventStatus"`
			Description string `json:"description"`
		}
		if json.Unmarshal(match[1], &listing) != nil || listing.Type != "Event" || lumaPage(listing.URL) != lumaPage(event.link) {
			continue
		}
		if strings.HasSuffix(listing.Status, "EventCancelled") || strings.HasSuffix(listing.Status, "EventPostponed") {
			return deadlineAlert{}
		}
		return publishedDeadline(listing.Description, event, zone)
	}
	return deadlineAlert{}
}

var (
	deadlineLead = regexp.MustCompile(`(?i)^(?:registration deadline|application deadline|deadline to (?:apply|register)|applications close|registration closes|apply by|register by|date limite (?:de candidature|d['’]inscription)|cl[oô]ture des (?:inscriptions|candidatures))\s*(?:(?:on|le)\s+|[:—–-]\s*)?(.+)$`)
	weekdayLead  = regexp.MustCompile(`(?i)^(?:Monday|Tuesday|Wednesday|Thursday|Friday|Saturday|Sunday|lundi|mardi|mercredi|jeudi|vendredi|samedi|dimanche)[, ]+`)
	isoDay       = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}\b`)
	isoTimestamp = regexp.MustCompile(`(?i)^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:Z|[+-]\d{2}:\d{2})`)
	dayFirst     = regexp.MustCompile(`(?i)^(\d{1,2})(?:st|nd|rd|th|er)?\s+([\p{L}.]+)(?:[, ]+(\d{4}))?\b`)
	monthFirst   = regexp.MustCompile(`(?i)^([\p{L}.]+)\s+(\d{1,2})(?:st|nd|rd|th)?(?:[, ]+(\d{4}))?\b`)
	deadlineTime = regexp.MustCompile(`(?i)^[, ]*(?:(?:at|à)\s+)?(\d{1,2})(?::|h)(\d{2})\s*(am|pm)?\s*(CET|CEST|UTC|GMT|BST)\b`)
)

var months = [][]string{
	{"jan", "january", "janv", "janvier"}, {"feb", "february", "fév", "févr", "février"},
	{"mar", "march", "mars"}, {"apr", "april", "avr", "avril"}, {"may", "mai"},
	{"jun", "june", "juin"}, {"jul", "july", "juil", "juillet"}, {"aug", "august", "août"},
	{"sep", "sept", "september", "septembre"}, {"oct", "october", "octobre"},
	{"nov", "november", "novembre"}, {"dec", "december", "déc", "décembre"},
}

func publishedDeadline(description string, event entry, zone *time.Location) deadlineAlert {
	var found deadlineAlert
	for line := range strings.SplitSeq(description, "\n") {
		line = strings.TrimLeftFunc(cleanText(line), func(r rune) bool {
			return unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) || unicode.Is(unicode.Cf, r)
		})
		match := deadlineLead.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		at, dateOnly := parseDeadlineDate(match[1], event.start.In(zone), zone)
		if at.IsZero() || day(at.In(zone)).Before(day(event.start.In(zone)).AddDate(0, 0, -180)) || day(at.In(zone)).After(day(event.start.In(zone))) {
			continue
		}
		if !dateOnly && !event.allDay && at.After(event.start) {
			continue
		}
		candidate := deadlineAlert{event: event, at: at, dateOnly: dateOnly}
		if !found.at.IsZero() && found.key() != candidate.key() {
			return deadlineAlert{}
		}
		found = candidate
	}
	return found
}

func parseDeadlineDate(raw string, eventStart time.Time, zone *time.Location) (time.Time, bool) {
	raw = weekdayLead.ReplaceAllString(strings.TrimSpace(raw), "")
	if stamp := isoTimestamp.FindString(raw); stamp != "" {
		at, _ := time.Parse(time.RFC3339, strings.ToUpper(stamp))
		return at, false
	}
	var date time.Time
	var tail string
	if iso := isoDay.FindString(raw); iso != "" {
		date, _ = time.ParseInLocation(time.DateOnly, iso, zone)
		tail = raw[len(iso):]
	} else {
		match := dayFirst.FindStringSubmatch(raw)
		if match == nil {
			match = monthFirst.FindStringSubmatch(raw)
			if match != nil {
				match[1], match[2] = match[2], match[1]
			}
		}
		if match == nil {
			return time.Time{}, false
		}
		monthName := strings.TrimRight(strings.ToLower(match[2]), ".")
		var month time.Month
		for index, names := range months {
			if slices.Contains(names, monthName) {
				month = time.Month(index + 1)
				break
			}
		}
		dayNumber, _ := strconv.Atoi(match[1])
		year, _ := strconv.Atoi(match[3])
		if month == 0 || dayNumber == 0 {
			return time.Time{}, false
		}
		if year == 0 {
			year = eventStart.Year()
			if time.Date(year, month, dayNumber, 0, 0, 0, 0, zone).After(day(eventStart)) {
				year--
			}
		}
		date, _ = time.ParseInLocation(time.DateOnly, fmt.Sprintf("%04d-%02d-%02d", year, month, dayNumber), zone)
		tail = raw[len(match[0]):]
	}
	clock := deadlineTime.FindStringSubmatch(tail)
	if date.IsZero() || clock == nil {
		return date, true
	}
	hour, _ := strconv.Atoi(clock[1])
	minute, _ := strconv.Atoi(clock[2])
	if hour > 23 || minute > 59 {
		return time.Time{}, false
	}
	if period := strings.ToLower(clock[3]); period != "" {
		if hour == 0 || hour > 12 {
			return time.Time{}, false
		}
		hour %= 12
		if period == "pm" {
			hour += 12
		}
	}
	name := strings.ToUpper(clock[4])
	offsets := map[string]int{"CET": 3600, "CEST": 7200, "BST": 3600, "UTC": 0, "GMT": 0}
	return time.Date(date.Year(), date.Month(), date.Day(), hour, minute, 0, 0, time.FixedZone(name, offsets[name])), false
}
