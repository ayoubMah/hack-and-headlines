package main

import (
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const rssHubLocal = "http://127.0.0.1:1200"

var (
	xHandle         = regexp.MustCompile(`^[a-zA-Z0-9_]{1,15}$`)
	instagramHandle = regexp.MustCompile(`^[a-zA-Z0-9_.]{1,30}$`)
	youtubeID       = regexp.MustCompile(`^UC[a-zA-Z0-9_-]{22}$`)
	feedTags        = regexp.MustCompile(`(?is)<(?:link|meta)\s+[^>]*>`)
	feedAttributes  = regexp.MustCompile(`(?i)([a-z_:][a-z0-9_:.\-]*)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)
)

func creatorEndpoint(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || !publicCreatorHost(u) || u.Scheme != "https" {
		return "", errors.New("use a public HTTPS profile, channel, or feed URL")
	}
	path := strings.Trim(u.Path, "/")
	switch creatorHost(u) {
	case "x.com", "twitter.com":
		if !xHandle.MatchString(path) {
			return "", errors.New("use the X profile URL")
		}
		return rssHubLocal + "/twitter/user/" + strings.ToLower(path), nil
	case "instagram.com":
		if !instagramHandle.MatchString(path) || path == "." || path == ".." {
			return "", errors.New("use the Instagram profile URL")
		}
		return rssHubLocal + "/instagram/user/" + strings.ToLower(path), nil
	case "youtube.com":
		parts := strings.Split(path, "/")
		if len(parts) >= 2 && parts[0] == "channel" && youtubeID.MatchString(parts[1]) {
			return youtubeFeed(parts[1]), nil
		}
		if strings.HasPrefix(parts[0], "@") {
			// Request the public channel metadata without a consent redirect.
			query := u.Query()
			query.Set("ucbcb", "1")
			u.RawQuery = query.Encode()
			return u.String(), nil
		}
	}
	return raw, nil
}

func publicCreatorHost(u *url.URL) bool {
	if u.User != nil {
		return false
	}
	host := creatorHost(u)
	if address := net.ParseIP(host); address != nil {
		return address.IsGlobalUnicast() && !address.IsPrivate()
	}
	return strings.Contains(host, ".") && !strings.HasSuffix(host, ".localhost") && !strings.HasSuffix(host, ".local")
}

func creatorHost(u *url.URL) string {
	return strings.TrimSuffix(strings.TrimPrefix(strings.ToLower(u.Hostname()), "www."), ".")
}

func allowedCreatorRedirect(initial, next *url.URL) bool {
	if initial.Host == "127.0.0.1:1200" {
		return next.Scheme == "http" && next.Host == initial.Host && next.User == nil
	}
	return next.Scheme == "https" && publicCreatorHost(next) && creatorHost(initial) == creatorHost(next)
}

func youtubeFeed(id string) string {
	return "https://www.youtube.com/feeds/videos.xml?channel_id=" + id
}

func fetchCreatorFeed(client *http.Client, raw, cached string) ([]entry, string, error) {
	endpoint, err := creatorEndpoint(raw)
	if err != nil {
		return nil, "", err
	}
	if cached != "" && cached != endpoint {
		initial, _ := url.Parse(endpoint)
		if previous, err := url.Parse(cached); err == nil && allowedCreatorRedirect(initial, previous) {
			posts, _, err := creatorItems(client, cached)
			if err == nil || creatorFeedTimedOut(err) {
				return posts, cached, err
			}
		}
	}
	posts, discovered, err := creatorItems(client, endpoint)
	if err != nil {
		return nil, "", err
	}
	if discovered == "" {
		return posts, endpoint, nil
	}
	posts, chained, err := creatorItems(client, discovered)
	if chained != "" && err == nil {
		err = errors.New("linked URL is not a feed")
	}
	return posts, discovered, err
}

func creatorItems(client *http.Client, endpoint string) ([]entry, string, error) {
	body, base, err := readFeed(client, endpoint)
	if creatorFeedTimedOut(err) {
		retry := *client
		retry.Timeout = 5 * time.Second
		body, base, err = readFeed(&retry, endpoint)
	}
	if err != nil {
		var requestError *url.Error
		if errors.As(err, &requestError) {
			return nil, "", fmt.Errorf("could not fetch feed: %w", requestError.Err)
		}
		return nil, "", err
	}
	items, err := parseCreatorXML(body)
	if err != nil {
		if base.Scheme == "https" {
			if discovered := discoverCreatorFeed(body, base); discovered != "" && discovered != base.String() {
				return nil, discovered, nil
			}
		}
		return nil, "", errors.New("no RSS or Atom feed found")
	}
	var public []entry
	for _, item := range items {
		if item.link == "" {
			continue
		}
		parsed, err := base.Parse(item.link)
		if err != nil || !publicCreatorHost(parsed) || validLink(parsed.String()) == "" {
			continue
		}
		item.link = parsed.String()
		public = append(public, item)
	}
	return public, "", nil
}

func creatorFeedTimedOut(err error) bool {
	var networkError net.Error
	return errors.As(err, &networkError) && networkError.Timeout()
}

func discoverCreatorFeed(body []byte, base *url.URL) string {
	var channelID string
	for _, tag := range feedTags.FindAll(body, -1) {
		attrs := make(map[string]string)
		for _, match := range feedAttributes.FindAllStringSubmatch(string(tag), -1) {
			attrs[strings.ToLower(match[1])] = html.UnescapeString(match[2] + match[3] + match[4])
		}
		if creatorHost(base) == "youtube.com" && attrs["itemprop"] == "channelId" && youtubeID.MatchString(attrs["content"]) {
			channelID = attrs["content"]
		}
		kind := strings.ToLower(strings.TrimSpace(strings.SplitN(attrs["type"], ";", 2)[0]))
		if attrs["href"] == "" || !strings.EqualFold(attrs["rel"], "alternate") || (kind != "application/rss+xml" && kind != "application/atom+xml") {
			continue
		}
		if target, err := base.Parse(attrs["href"]); err == nil && allowedCreatorRedirect(base, target) {
			return target.String()
		}
	}
	if channelID != "" {
		return youtubeFeed(channelID)
	}
	return ""
}

func parseCreatorXML(body []byte) ([]entry, error) {
	var feed struct {
		XMLName xml.Name
		Entries []struct {
			Title     string `xml:"title"`
			Published string `xml:"published"`
			Updated   string `xml:"updated"`
			Links     []struct {
				Rel  string `xml:"rel,attr"`
				Href string `xml:"href,attr"`
			} `xml:"link"`
		} `xml:"entry"`
	}
	if err := xml.Unmarshal(body, &feed); err != nil {
		return nil, err
	}
	if feed.XMLName.Local == "rss" {
		return parseRSS(body)
	}
	if feed.XMLName.Local != "feed" || feed.XMLName.Space != "http://www.w3.org/2005/Atom" {
		return nil, errors.New("unsupported feed format")
	}
	var items []entry
	for _, item := range feed.Entries {
		date := item.Published
		if date == "" {
			date = item.Updated
		}
		published, _ := time.Parse(time.RFC3339, strings.TrimSpace(date))
		for _, link := range item.Links {
			if (link.Rel == "" || link.Rel == "alternate") && link.Href != "" {
				items = append(items, entry{title: item.Title, link: link.Href, start: published})
				break
			}
		}
	}
	return items, nil
}
