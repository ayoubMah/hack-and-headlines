package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

type creatorSource struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

type creatorPost struct {
	Title     string    `json:"title"`
	Link      string    `json:"link"`
	Creator   string    `json:"-"`
	Published time.Time `json:"published"`
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
	Include   bool      `json:"include"`
}

func (post creatorPost) date() time.Time {
	if post.Published.IsZero() {
		return post.FirstSeen
	}
	return post.Published
}

type creatorFeedState struct {
	Posts    map[string]creatorPost `json:"posts"`
	Endpoint string                 `json:"endpoint,omitempty"`
}

func creatorSources(path string) ([]creatorSource, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var config struct {
		Sources []creatorSource `json:"sources"`
	}
	if err := json.Unmarshal(data, &config); err != nil || config.Sources == nil {
		return nil, errors.New("invalid watchlist JSON: expected a sources array")
	}
	seen := make(map[string]bool)
	for index, item := range config.Sources {
		config.Sources[index].Name = cleanText(item.Name)
		config.Sources[index].URL = validLink(item.URL)
		if config.Sources[index].Name == "" || config.Sources[index].URL == "" {
			return nil, fmt.Errorf("watchlist source %d requires a name and an HTTPS URL", index+1)
		}
		if _, err := creatorEndpoint(config.Sources[index].URL); err != nil {
			return nil, fmt.Errorf("watchlist source %d: %w", index+1, err)
		}
		if seen[config.Sources[index].URL] {
			return nil, fmt.Errorf("watchlist source %d has a duplicate URL", index+1)
		}
		seen[config.Sources[index].URL] = true
	}
	return config.Sources, nil
}

func readCreatorCache(path string) (map[string]creatorFeedState, error) {
	cached := make(map[string]creatorFeedState)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return cached, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &cached); err != nil || cached == nil {
		return nil, errors.New("invalid creator feed cache")
	}
	return cached, nil
}

func collectCreators(watchlist, output string, now time.Time) error {
	sources, err := creatorSources(watchlist)
	if err != nil || len(sources) == 0 {
		return err
	}
	path := filepath.Join(filepath.Dir(output), "creator-cache.json")
	cached, err := readCreatorCache(path)
	if err != nil {
		return err
	}
	type fetched struct {
		items    []entry
		endpoint string
		err      error
	}
	results := make([]fetched, len(sources))
	client := creatorClient()
	workers := make(chan struct{}, 6)
	var pending sync.WaitGroup
	for index, item := range sources {
		pending.Add(1)
		go func() {
			defer pending.Done()
			workers <- struct{}{}
			defer func() { <-workers }()
			old := cached[item.URL]
			posts, endpoint, err := fetchCreatorFeed(client, item.URL, old.Endpoint)
			results[index] = fetched{posts, endpoint, err}
		}()
	}
	pending.Wait()
	updated := make(map[string]creatorFeedState, len(sources))
	failed := 0
	for index, item := range sources {
		result := results[index]
		old, exists := cached[item.URL]
		if result.err != nil {
			failed++
			log.Printf("creator feed %q: %v", item.Name, result.err)
			if exists {
				updated[item.URL] = old
			}
			continue
		}
		updated[item.URL] = recordCreatorPosts(old, result.endpoint, result.items, now)
		log.Printf("creator feed %q: %d entries checked", item.Name, len(result.items))
	}
	if failed == len(sources) {
		return errors.New("no creator feeds were reachable")
	}
	data, err := json.Marshal(updated)
	if err != nil {
		return err
	}
	return writeDigest(path, string(data)+"\n")
}

func recordCreatorPosts(old creatorFeedState, endpoint string, items []entry, now time.Time) creatorFeedState {
	posts := make(map[string]creatorPost)
	for key, post := range old.Posts {
		if post.LastSeen.After(now.AddDate(0, 0, -7)) {
			posts[key] = post
		}
	}
	for _, item := range items {
		link := validLink(item.link)
		title := cleanText(item.title)
		if link == "" || title == "" || item.start.After(now) || (!item.start.IsZero() && !item.start.After(now.AddDate(0, 0, -7))) {
			continue
		}
		key := normalizeLink(link)
		if post, seen := old.Posts[key]; seen {
			post.LastSeen = now
			posts[key] = post
			continue
		}
		recent := !item.start.IsZero() && !item.start.Before(now.Add(-24*time.Hour))
		posts[key] = creatorPost{Title: title, Link: link, Published: item.start, FirstSeen: now, LastSeen: now, Include: old.Posts != nil || recent}
	}
	return creatorFeedState{Posts: posts, Endpoint: endpoint}
}

func recentCreatorPosts(watchlist, output string, now time.Time) ([]creatorPost, error) {
	sources, err := creatorSources(watchlist)
	if err != nil || len(sources) == 0 {
		return nil, err
	}
	if output == "-" {
		return nil, errors.New("a file path for -out is required to read the creator cache")
	}
	cached, err := readCreatorCache(filepath.Join(filepath.Dir(output), "creator-cache.json"))
	if err != nil {
		return nil, err
	}
	var posts []creatorPost
	seen := make(map[string]bool)
	for _, item := range sources {
		for key, post := range cached[item.URL].Posts {
			if seen[key] || !post.Include || post.date().Before(now.Add(-48*time.Hour)) {
				continue
			}
			post.Creator = item.Name
			posts = append(posts, post)
			seen[key] = true
		}
	}
	slices.SortFunc(posts, func(a, b creatorPost) int {
		if order := b.date().Compare(a.date()); order != 0 {
			return order
		}
		if a.Link < b.Link {
			return -1
		}
		if a.Link > b.Link {
			return 1
		}
		return 0
	})
	return posts, nil
}

func creatorClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DialContext = dialCreatorFeed
	return &http.Client{
		Transport: transport,
		Timeout:   10 * time.Second,
		CheckRedirect: func(request *http.Request, via []*http.Request) error {
			if len(via) >= 5 || !allowedCreatorRedirect(via[0].URL, request.URL) {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}
}

var carrierNAT = netip.MustParsePrefix("100.64.0.0/10")

func dialCreatorFeed(ctx context.Context, network, address string) (net.Conn, error) {
	dialer := net.Dialer{}
	// Only the two profile routes generated by creatorEndpoint use local RSSHub.
	if address == "127.0.0.1:1200" {
		return dialer.DialContext(ctx, network, address)
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	lastError := errors.New("creator feed does not resolve to a public address")
	for _, ip := range addresses {
		ip = ip.Unmap()
		if !ip.IsGlobalUnicast() || ip.IsPrivate() || carrierNAT.Contains(ip) {
			continue
		}
		connection, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return connection, nil
		}
		lastError = err
	}
	return nil, lastError
}
