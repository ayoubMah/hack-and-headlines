package main

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

type creatorTestTransport func(*http.Request) (*http.Response, error)

func (transport creatorTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return transport(req)
}

func TestCreatorFeedRetriesTimeout(t *testing.T) {
	const profile = "https://www.youtube.com/@Example"
	cached := youtubeFeed("UC0123456789012345678901")
	for _, recovered := range []bool{false, true} {
		attempts := 0
		client := &http.Client{Transport: creatorTestTransport(func(req *http.Request) (*http.Response, error) {
			t.Helper()
			attempts++
			if req.URL.String() != cached {
				t.Fatalf("unexpected request to %s", req.URL)
			}
			if attempts == 1 || !recovered {
				return nil, context.DeadlineExceeded
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Request:    req,
				Body:       io.NopCloser(strings.NewReader(`<feed xmlns="http://www.w3.org/2005/Atom"/>`)),
			}, nil
		})}
		_, endpoint, err := fetchCreatorFeed(client, profile, cached)
		if attempts != 2 || endpoint != cached || (recovered && err != nil) || (!recovered && !creatorFeedTimedOut(err)) {
			t.Fatalf("recovered=%t, attempts=%d, endpoint=%q, error=%v", recovered, attempts, endpoint, err)
		}
	}
}

func TestCreatorFeedRoutesAndDiscovery(t *testing.T) {
	const id = "UC0123456789012345678901"
	for _, test := range []struct{ input, want string }{
		{"https://x.com/Example_1", rssHubLocal + "/twitter/user/example_1"},
		{"https://www.instagram.com/Example.One/?igsh=abc", rssHubLocal + "/instagram/user/example.one"},
		{"https://www.youtube.com/channel/" + id + "/videos", youtubeFeed(id)},
		{"https://www.youtube.com/@Example", "https://www.youtube.com/@Example?ucbcb=1"},
		{"https://www.youtube.com/@Example/videos?view=0", "https://www.youtube.com/@Example/videos?ucbcb=1&view=0"},
		{"https://example.com/blog/feed.xml", "https://example.com/blog/feed.xml"},
	} {
		if got, err := creatorEndpoint(test.input); err != nil || got != test.want {
			t.Errorf("creatorEndpoint(%s) = %s, %v, want %s", test.input, got, err, test.want)
		}
	}
	for _, raw := range []string{"http://127.0.0.1:1200", "https://192.168.1.1/news.xml", "https://x.com/example/status/1", "https://instagram.com/p/example"} {
		if _, err := creatorEndpoint(raw); err == nil {
			t.Errorf("unexpectedly accepted %s", raw)
		}
	}
	base, _ := url.Parse("https://example.com/blog/")
	markup := `<link rel="alternate" type="application/rss+xml" href="https://127.0.0.1/">` +
		`<link href="feed.atom?a=1&amp;b=2" type='application/atom+xml' rel=alternate>`
	if got := discoverCreatorFeed([]byte(markup), base); got != "https://example.com/blog/feed.atom?a=1&b=2" {
		t.Fatalf("feed discovery returned %q", got)
	}
}

func TestCreatorAtomAndFirstPoll(t *testing.T) {
	now := time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC)
	items, err := parseCreatorXML([]byte(`<feed xmlns="http://www.w3.org/2005/Atom"><entry>
	<title>New &amp; useful</title><published>2026-11-30T07:00:00Z</published><updated>2026-12-01T00:00:00Z</updated>
	<link rel="enclosure" href="https://example.com/file"/><link rel="alternate" href="https://example.com/item"/>
	</entry></feed>`))
	if err != nil || len(items) != 1 || items[0].link != "https://example.com/item" || !items[0].start.Equal(now.Add(-time.Hour)) {
		t.Fatalf("unexpected Atom entries: %#v, %v", items, err)
	}
	sticky := entry{title: "Pinned without date", link: "https://example.com/pinned"}
	items = append(items, sticky)
	first := recordCreatorPosts(creatorFeedState{}, "https://example.com/feed", items, now)
	if len(first.Posts) != 2 || !first.Posts["example.com/item"].Include || first.Posts["example.com/pinned"].Include {
		t.Fatalf("first poll did not distinguish fresh posts from the baseline: %#v", first.Posts)
	}
	second := recordCreatorPosts(first, first.Endpoint, []entry{sticky, {title: "New undated post", link: "https://example.com/new"}}, now.AddDate(0, 0, 8))
	if second.Posts["example.com/pinned"].Include || !second.Posts["example.com/new"].Include {
		t.Fatalf("poll did not retain the older pinned post's baseline: %#v", second.Posts)
	}
}

func TestCreatorTelegramPostsUseDeliveryHistory(t *testing.T) {
	now := time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC)
	report := digest{now: now, creators: []creatorPost{
		{Title: "An update", Link: "https://example.com/update", Creator: "Test & Author"},
	}}
	history := telegramHistory{Events: make(map[string]sentEvent)}
	message := report.telegram(&history)
	if !strings.Contains(message, "People you follow") || !strings.Contains(message, "Test &amp; Author") {
		t.Fatalf("missing creator digest: %s", message)
	}
	if again := report.telegram(&history); strings.Contains(again, "People you follow") {
		t.Fatalf("creator item was sent twice: %s", again)
	}
}
