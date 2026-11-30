package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	_ "time/tzdata"
)

const (
	eventDays = 90
	newsDays  = 7
)

type entry struct {
	title, link, detail, location, source string
	start, end                            time.Time
	allDay, paris                         bool
	kind                                  string
	topics                                []string
	interest                              string
	priority                              int
}

type source struct {
	name, url, kind string
	parse           func([]byte) ([]entry, error)
}

type result struct {
	source  source
	entries []entry
	err     error
}

type digest struct {
	now                                 time.Time
	unavailable                         []string
	parisHackathons, parisEvents        []entry
	europeHackathons, europeConferences []entry
	news                                []entry
	newsletter                          *entry
	hackathons                          []entry
	deadlines                           []deadlineAlert
	creators                            []creatorPost
}

func main() {
	out := flag.String("out", "-", "output Markdown file, or - for stdout")
	watchlist := flag.String("watchlist", "", "private creator watchlist JSON file")
	collect := flag.Bool("collect-creators", false, "refresh the creator watchlist without writing the digest or sending Telegram")
	manage := flag.Bool("manage-creators", false, "manage the private watchlist through Telegram")
	watchlistUI := flag.Bool("watchlist-ui", false, "serve the private watchlist form on loopback")
	flag.Parse()
	if flag.NArg() != 0 {
		log.Fatal("unexpected arguments")
	}
	if (*collect && (*manage || *watchlistUI)) || (*manage && *watchlistUI) {
		log.Fatal("choose one creator mode")
	}
	if *watchlistUI {
		if *watchlist == "" {
			log.Fatal("a private watchlist file is required")
		}
		if err := serveWatchlist(*watchlist); err != nil {
			log.Fatal(err)
		}
		return
	}
	if *manage {
		if *watchlist == "" || *out == "-" {
			log.Fatal("creator management requires -watchlist and a file path for -out")
		}
		if err := manageCreators(*watchlist, *out); err != nil {
			log.Fatal(err)
		}
		return
	}
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		log.Fatal(err)
	}
	now := time.Now().In(paris)
	if *collect {
		if *watchlist == "" || *out == "-" {
			log.Fatal("creator collection requires -watchlist and a file path for -out")
		}
		if err := collectCreators(*watchlist, *out, now); err != nil {
			log.Fatal(err)
		}
		return
	}
	results := fetchAll(&http.Client{Timeout: 15 * time.Second}, sources(now))
	for _, item := range results {
		if item.err != nil {
			log.Printf("%s: %v", item.source.name, item.err)
		}
	}
	report, err := buildDigest(now, results)
	if err != nil {
		log.Fatal(err)
	}
	deadlines, failed := upcomingDeadlines(now, report.hackathons)
	report.deadlines = deadlines
	if failed > 0 {
		log.Printf("registration deadline lookup failed for %d organizer pages", failed)
	}
	if *watchlist != "" {
		posts, err := recentCreatorPosts(*watchlist, *out, now)
		if err != nil {
			log.Printf("creator watchlist: %v", err)
		} else {
			report.creators = posts
		}
	}
	if err := writeDigest(*out, report.markdown()); err != nil {
		log.Fatal(err)
	}
	if err := deliverTelegram(*out, report); err != nil {
		log.Fatal(err)
	}
}

func fetchAll(client *http.Client, sources []source) []result {
	results := make([]result, len(sources))
	var workers sync.WaitGroup
	for index, feed := range sources {
		workers.Add(1)
		go func() {
			defer workers.Done()
			entries, err := fetch(client, feed)
			results[index] = result{feed, entries, err}
		}()
	}
	workers.Wait()
	return results
}

func fetch(client *http.Client, feed source) ([]entry, error) {
	body, _, err := readFeed(client, feed.url)
	if err != nil {
		return nil, err
	}
	entries, err := feed.parse(body)
	for index := range entries {
		if entries[index].kind == "" {
			entries[index].kind = feed.kind
		}
		entries[index].source = feed.name
	}
	return entries, err
}

func readFeed(client *http.Client, endpoint string) ([]byte, *url.URL, error) {
	request, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, nil, err
	}
	request.Header.Set("User-Agent", "TechDigest/1.0 (personal digest)")
	response, err := client.Do(request)
	if err != nil {
		return nil, nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("HTTP %d", response.StatusCode)
	}
	const maxBytes = 4 << 20
	body, err := io.ReadAll(io.LimitReader(response.Body, maxBytes+1))
	if err != nil {
		return nil, nil, err
	}
	if len(body) > maxBytes {
		return nil, nil, errors.New("feed exceeds 4 MiB")
	}
	return body, response.Request.URL, nil
}

func buildDigest(now time.Time, results []result) (digest, error) {
	var paris, parisHackathons, hackathons, conferences, news, newsletter []entry
	var unavailable []string
	var usableEvent, usableNews bool
	today := day(now)
	for _, item := range results {
		if item.err != nil {
			unavailable = append(unavailable, item.source.name)
			continue
		}
		switch item.source.kind {
		case "news", "newsletter":
			usableNews = true
		default:
			usableEvent = true
		}
		for _, event := range item.entries {
			event.title = cleanText(event.title)
			event.link = validLink(event.link)
			if event.title == "" || event.link == "" || event.start.IsZero() {
				continue
			}
			switch event.kind {
			case "news", "newsletter":
				if event.start.Before(now.AddDate(0, 0, -newsDays)) || event.start.After(now) {
					continue
				}
				if event.kind == "newsletter" {
					newsletter = append(newsletter, event)
				} else {
					news = append(news, event)
				}
			default:
				if !eventInWindow(event, now, today) {
					continue
				}
				event.priority, event.interest = rankEvent(event, now)
				switch {
				case event.paris && event.kind == "hackathon":
					parisHackathons = append(parisHackathons, event)
				case event.paris:
					paris = append(paris, event)
				case event.kind == "hackathon":
					hackathons = append(hackathons, event)
				default:
					conferences = append(conferences, event)
				}
			}
		}
	}
	if !usableEvent || !usableNews {
		return digest{}, errors.New("need at least one working event source and one working news source")
	}

	seenLinks := make(map[string]bool)
	report := digest{
		now:               now,
		unavailable:       unavailable,
		parisHackathons:   selectEvents(parisHackathons, now.Location(), seenLinks, len(parisHackathons)),
		parisEvents:       selectEvents(paris, now.Location(), seenLinks, len(paris)),
		europeHackathons:  selectEvents(hackathons, now.Location(), seenLinks, len(hackathons)),
		europeConferences: selectEvents(conferences, now.Location(), seenLinks, len(conferences)),
		news:              selectNews(news),
		hackathons:        append(append([]entry(nil), parisHackathons...), hackathons...),
	}
	if len(newsletter) > 0 {
		latest := slices.MaxFunc(newsletter, func(a, b entry) int { return a.start.Compare(b.start) })
		report.newsletter = &latest
	}
	return report, nil
}

func (report digest) markdown() string {
	var output strings.Builder
	fmt.Fprintf(&output, "# Tech digest · %s\n\n", report.now.Format("2 January 2006, 15:04 MST"))
	fmt.Fprintf(&output, "Upcoming events over %d days. AI news from the past %d days.\n\n", eventDays, newsDays)
	if len(report.unavailable) > 0 {
		fmt.Fprintf(&output, "Source fetch failed: %s. Coverage is incomplete today.\n\n", strings.Join(report.unavailable, ", "))
	}
	zone := report.now.Location()
	if len(report.deadlines) > 0 {
		output.WriteString("## Registration deadlines\n\n")
		for _, alert := range report.deadlines {
			fmt.Fprintf(&output, "- **%s** · [%s](<%s>)\n", alert.label(zone), markdown(alert.event.title), alert.event.link)
		}
		output.WriteByte('\n')
	}
	writeEvents(&output, "Hackathons in Paris and Île-de-France", report.parisHackathons, zone, 4)
	writeEvents(&output, "Other tech events in Paris and Île-de-France", report.parisEvents, zone, 5)
	writeEvents(&output, "Hackathons elsewhere in Europe", report.europeHackathons, zone, 5)
	writeEvents(&output, "Tech conferences elsewhere in Europe", report.europeConferences, zone, 5)
	if len(report.creators) > 0 {
		output.WriteString("## People you follow\n\n")
		for _, post := range report.creators[:min(12, len(report.creators))] {
			fmt.Fprintf(&output, "- [%s](<%s>) · %s\n", markdown(post.Title), post.Link, markdown(post.Creator))
		}
		output.WriteByte('\n')
	}
	writeNews(&output, report.news, report.newsletter, zone)
	return output.String()
}

func eventInWindow(item entry, now, today time.Time) bool {
	end := item.end
	if end.IsZero() {
		end = item.start
	}
	if item.allDay {
		return !end.Before(today) && item.start.Before(today.AddDate(0, 0, eventDays+1))
	}
	return !end.Before(now) && item.start.Before(today.AddDate(0, 0, eventDays+1))
}

func day(at time.Time) time.Time {
	return time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, at.Location())
}

func selectEvents(entries []entry, zone *time.Location, seenLinks map[string]bool, limit int) []entry {
	slices.SortStableFunc(entries, func(a, b entry) int {
		if a.priority != b.priority {
			return b.priority - a.priority
		}
		dateOrder := day(a.start.In(zone)).Compare(day(b.start.In(zone)))
		if dateOrder != 0 {
			return dateOrder
		}
		if a.allDay != b.allDay {
			if a.allDay {
				return 1
			}
			return -1
		}
		return a.start.Compare(b.start)
	})
	seenEvents := make(map[string]bool)
	var selected []entry
	for _, item := range entries {
		key := titleKey(item.title) + "|" + item.start.In(zone).Format(time.DateOnly)
		urlKey := normalizeLink(item.link)
		if seenEvents[key] || seenLinks[urlKey] {
			continue
		}
		selected = append(selected, item)
		seenEvents[key] = true
		seenLinks[urlKey] = true
		if len(selected) == limit {
			break
		}
	}
	return selected
}

func eventDate(item entry, zone *time.Location) string {
	if !item.allDay {
		return item.start.In(zone).Format("02 Jan, 15:04")
	}
	date := item.start.In(zone).Format("02 Jan")
	if item.end.After(item.start) {
		date += "–" + item.end.In(zone).Format("02 Jan")
	}
	return date
}

func writeEvents(output *strings.Builder, title string, entries []entry, zone *time.Location, limit int) {
	fmt.Fprintf(output, "## %s\n\n", title)
	for _, item := range entries[:min(limit, len(entries))] {
		fmt.Fprintf(output, "- **%s** · [%s](<%s>) · %s\n", eventDate(item, zone), markdown(item.title), item.link, markdown(item.location))
	}
	if len(entries) == 0 {
		output.WriteString("No upcoming listings in the available feeds.\n")
	}
	output.WriteByte('\n')
}

func selectNews(news []entry) []entry {
	slices.SortStableFunc(news, func(a, b entry) int { return b.start.Compare(a.start) })
	seenLinks, seenTitles := make(map[string]bool), make(map[string]bool)
	perPublisher := make(map[string]int)
	var selected []entry
	for _, item := range news {
		link, title := normalizeLink(item.link), titleKey(item.title)
		if seenLinks[link] || seenTitles[title] || perPublisher[item.source] == 2 {
			continue
		}
		selected = append(selected, item)
		seenLinks[link], seenTitles[title] = true, true
		perPublisher[item.source]++
		if len(selected) == 5 {
			break
		}
	}
	return selected
}

func writeNews(output *strings.Builder, news []entry, newsletter *entry, zone *time.Location) {
	output.WriteString("## AI news TLDR\n\n")
	for _, item := range news {
		fmt.Fprintf(output, "- [%s](<%s>) · %s, %s", markdown(item.title), item.link, item.source, item.start.In(zone).Format("02 Jan"))
		if detail := excerpt(cleanText(item.detail), 150); detail != "" && titleKey(detail) != titleKey(item.title) {
			fmt.Fprintf(output, " — %s", markdown(detail))
		}
		output.WriteByte('\n')
	}
	if newsletter != nil {
		fmt.Fprintf(output, "- **Latest [TLDR AI edition](<%s>)** · %s — %s\n", newsletter.link, newsletter.start.In(zone).Format("02 Jan"), markdown(newsletter.title))
	}
	if len(news) == 0 && newsletter == nil {
		output.WriteString("No recent items in the available feeds.\n")
	}
}

func writeDigest(path, digest string) error {
	if path == "-" {
		_, err := io.WriteString(os.Stdout, digest)
		return err
	}
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(directory, ".digest-*.md")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := io.WriteString(file, digest)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
