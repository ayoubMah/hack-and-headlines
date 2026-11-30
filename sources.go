package main

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
)

func sources(now time.Time) []source {
	zone := now.Location()
	feeds := []source{
		{"AI Lounge Paris", "https://ai.lounge.ai/api/calendar/meetups.ics?city=Paris", "meetup", func(body []byte) ([]entry, error) {
			return parseCalendar(body, zone)
		}},
		{"HackTrack EU", "https://hacktrack-eu.vercel.app/api/hackathons?status=upcoming", "hackathon", func(body []byte) ([]entry, error) {
			return parseHackathons(body, zone)
		}},
		{"OpenAI", "https://openai.com/news/rss.xml", "news", parseRSS},
		{"Google DeepMind", "https://deepmind.google/blog/rss.xml", "news", parseRSS},
		{"Hugging Face", "https://huggingface.co/blog/feed.xml", "news", parseRSS},
		{"TLDR AI", "https://tldr.tech/api/rss/ai", "newsletter", parseRSS},
	}
	for year := now.Year(); year <= now.AddDate(0, 0, eventDays).Year(); year++ {
		for _, topic := range []string{"devops", "opensource", "data"} {
			feeds = append(feeds, source{
				fmt.Sprintf("Confs.tech %s %d", topic, year),
				fmt.Sprintf("https://raw.githubusercontent.com/tech-conferences/conference-data/main/conferences/%d/%s.json", year, topic),
				"conference",
				func(body []byte) ([]entry, error) { return parseConferences(body, zone, topic) },
			})
		}
	}
	return feeds
}

func parseHackathons(body []byte, zone *time.Location) ([]entry, error) {
	var response struct {
		Data []struct {
			Name, City, Country, URL string
			CountryCode              string `json:"country_code"`
			Start                    string `json:"date_start"`
			End                      string `json:"date_end"`
			Topics                   []string
		}
	}
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, err
	}
	if response.Data == nil {
		return nil, errors.New("missing data array")
	}
	var entries []entry
	for _, item := range response.Data {
		country := item.Country
		if country == "" {
			country = item.CountryCode
		}
		if strings.TrimSpace(item.City) == "" || country == "" {
			continue
		}
		entries = append(entries, entry{
			title: item.Name, link: item.URL, location: item.City + ", " + country,
			start: dateOnly(item.Start, zone), end: dateOnly(item.End, zone),
			allDay: true, paris: parisCity(item.City, country), topics: item.Topics,
		})
	}
	return entries, nil
}

func parseConferences(body []byte, zone *time.Location, topic string) ([]entry, error) {
	var records []struct {
		Name, City, Country, URL, StartDate, EndDate string
	}
	if err := json.Unmarshal(body, &records); err != nil {
		return nil, err
	}
	if records == nil {
		return nil, errors.New("missing conference array")
	}
	var entries []entry
	for _, item := range records {
		if !europeanCountry(item.Country) || strings.TrimSpace(item.City) == "" {
			continue
		}
		entries = append(entries, entry{
			title: item.Name, link: item.URL, location: item.City + ", " + item.Country,
			start: dateOnly(item.StartDate, zone), end: dateOnly(item.EndDate, zone),
			allDay: true, paris: parisCity(item.City, item.Country), topics: []string{topic},
		})
	}
	return entries, nil
}

func dateOnly(raw string, zone *time.Location) time.Time {
	date, _, _ := strings.Cut(raw, "T")
	parsed, _ := time.ParseInLocation(time.DateOnly, date, zone)
	return parsed
}

func parisCity(city, country string) bool {
	if country != "FR" && !strings.EqualFold(country, "France") {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(city)) {
	case "paris", "paris, idf", "aubervilliers", "bagnolet", "boulogne-billancourt", "courbevoie", "créteil", "issy-les-moulineaux", "la défense", "levallois-perret", "montreuil", "nanterre", "neuilly-sur-seine", "palaiseau", "puteaux", "saint-cloud", "saint-denis", "saint-ouen-sur-seine", "saclay", "versailles", "vincennes":
		return true
	}
	return false
}

func europeanCountry(country string) bool {
	switch strings.ToLower(strings.TrimSpace(country)) {
	case "albania", "andorra", "armenia", "austria", "azerbaijan", "belarus", "belgium", "bosnia and herzegovina", "bulgaria", "croatia", "cyprus", "czech republic", "czechia", "denmark", "estonia", "finland", "france", "georgia", "germany", "greece", "hungary", "iceland", "ireland", "italy", "kosovo", "latvia", "liechtenstein", "lithuania", "luxembourg", "malta", "monaco", "moldova", "montenegro", "netherlands", "the netherlands", "north macedonia", "norway", "poland", "portugal", "romania", "russia", "san marino", "serbia", "slovak republic", "slovakia", "slovenia", "spain", "sweden", "switzerland", "turkey", "türkiye", "uk", "u.k.", "ukraine", "united kingdom", "england", "scotland", "wales", "northern ireland", "vatican city":
		return true
	}
	return false
}

func parseRSS(body []byte) ([]entry, error) {
	var feed struct {
		XMLName xml.Name `xml:"rss"`
		Channel *struct {
			Items []struct {
				Title       string `xml:"title"`
				Link        string `xml:"link"`
				Description string `xml:"description"`
				Date        string `xml:"pubDate"`
			} `xml:"item"`
		} `xml:"channel"`
	}
	if err := xml.Unmarshal(body, &feed); err != nil {
		return nil, err
	}
	if feed.Channel == nil {
		return nil, errors.New("missing RSS channel")
	}
	var entries []entry
	for _, item := range feed.Channel.Items {
		var published time.Time
		for _, format := range []string{time.RFC1123Z, time.RFC1123, time.RFC822Z, time.RFC822, time.RFC3339} {
			if at, err := time.Parse(format, strings.TrimSpace(item.Date)); err == nil {
				published = at
				break
			}
		}
		entries = append(entries, entry{title: item.Title, link: item.Link, detail: item.Description, start: published})
	}
	return entries, nil
}

// AI Lounge publishes concrete VEVENT occurrences with UTC timestamps.
func parseCalendar(body []byte, zone *time.Location) ([]entry, error) {
	calendar := strings.TrimSpace(string(bytes.TrimPrefix(body, []byte{0xef, 0xbb, 0xbf})))
	calendar = strings.ReplaceAll(calendar, "\r\n", "\n")
	if !strings.HasPrefix(calendar, "BEGIN:VCALENDAR\n") || !strings.HasSuffix(calendar, "\nEND:VCALENDAR") {
		return nil, errors.New("invalid iCalendar document")
	}
	calendar = strings.NewReplacer("\n ", "", "\n\t", "").Replace(calendar)
	var entries []entry
	var current entry
	var inEvent, cancelled bool
	for _, line := range strings.Split(calendar, "\n") {
		switch line {
		case "BEGIN:VEVENT":
			current = entry{paris: true, location: "Paris area"}
			inEvent, cancelled = true, false
		case "END:VEVENT":
			if inEvent && !cancelled {
				if current.allDay && !current.end.IsZero() {
					// iCalendar marks the day after the last all-day occurrence.
					current.end = current.end.AddDate(0, 0, -1)
				}
				if strings.Contains(titleKey(current.title), "hackathon") {
					current.kind = "hackathon"
				}
				entries = append(entries, current)
			}
			inEvent = false
		default:
			if !inEvent {
				continue
			}
			property, value, ok := strings.Cut(line, ":")
			if !ok {
				continue
			}
			name, parameters, _ := strings.Cut(property, ";")
			switch name {
			case "SUMMARY":
				current.title = calendarText(value)
			case "DESCRIPTION":
				current.detail = calendarText(value)
			case "URL":
				current.link = value
			case "LOCATION":
				venue, _, _ := strings.Cut(calendarText(value), ",")
				if venue = strings.TrimSpace(venue); venue != "" {
					current.location = venue
				}
			case "STATUS":
				cancelled = value == "CANCELLED"
			case "DTSTART":
				current.start, current.allDay = calendarTime(value, parameters, zone)
			case "DTEND":
				current.end, _ = calendarTime(value, parameters, zone)
			}
		}
	}
	if inEvent {
		return nil, errors.New("missing end of calendar event")
	}
	return entries, nil
}

func calendarTime(value, parameters string, zone *time.Location) (time.Time, bool) {
	if len(value) == len("20060102") {
		at, _ := time.ParseInLocation("20060102", value, zone)
		return at, true
	}
	if strings.HasSuffix(value, "Z") {
		at, _ := time.Parse("20060102T150405Z", value)
		return at, false
	}
	for parameter := range strings.SplitSeq(parameters, ";") {
		if name, ok := strings.CutPrefix(parameter, "TZID="); ok {
			location, err := time.LoadLocation(strings.Trim(name, `"`))
			if err != nil {
				return time.Time{}, false
			}
			zone = location
			break
		}
	}
	at, _ := time.ParseInLocation("20060102T150405", value, zone)
	return at, false
}

var calendarEscapes = strings.NewReplacer(`\\`, `\`, `\,`, `,`, `\;`, `;`, `\n`, " ", `\N`, " ")

func calendarText(value string) string {
	return calendarEscapes.Replace(value)
}

var tags = regexp.MustCompile(`</?[A-Za-z][^>]*>`)
var markdownEscapes = strings.NewReplacer(`\`, `\\`, `[`, `\[`, `]`, `\]`, `*`, `\*`, `_`, `\_`, "`", "\\`", `<`, `\<`, `>`, `\>`, `&`, `&amp;`)

func cleanText(value string) string {
	value = tags.ReplaceAllString(html.UnescapeString(value), " ")
	return strings.Join(strings.Fields(value), " ")
}

func markdown(value string) string {
	return markdownEscapes.Replace(strings.Join(strings.Fields(value), " "))
}

func excerpt(value string, limit int) string {
	characters := []rune(value)
	if len(characters) <= limit {
		return value
	}
	prefix := string(characters[:limit])
	if space := strings.LastIndexByte(prefix, ' '); space >= limit/2 {
		prefix = prefix[:space]
	}
	return prefix + "…"
}

func validLink(value string) string {
	value = strings.TrimSpace(value)
	parsed, err := url.Parse(value)
	if err != nil || parsed.Hostname() == "" || parsed.User != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return ""
	}
	if strings.ContainsAny(value, "<>\\") || strings.ContainsFunc(value, unicode.IsSpace) {
		return ""
	}
	return parsed.String()
}

func normalizeLink(value string) string {
	if luma := lumaPage(value); luma != "" {
		return strings.TrimPrefix(luma, "https://")
	}
	parsed, _ := url.Parse(value)
	host := strings.TrimPrefix(strings.ToLower(parsed.Host), "www.")
	if host == "lu.ma" {
		host = "luma.com"
	}
	query := parsed.Query()
	for name := range query {
		if strings.HasPrefix(strings.ToLower(name), "utm_") {
			query.Del(name)
		}
	}
	key := host + strings.TrimRight(parsed.EscapedPath(), "/")
	if len(query) > 0 {
		key += "?" + query.Encode()
	}
	return key
}

func titleKey(value string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(value), func(character rune) bool {
		return !unicode.IsLetter(character) && !unicode.IsNumber(character)
	}), " ")
}
