package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrivateWatchlistForm(t *testing.T) {
	form := &watchlistWeb{path: filepath.Join(t.TempDir(), "watchlist.json"), csrf: "test-token", check: func(string) error { return nil }}
	request := func(method, host string, values url.Values) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "/", strings.NewReader(values.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Host = host
		response := httptest.NewRecorder()
		form.ServeHTTP(response, req)
		return response
	}
	if page := request(http.MethodGet, watchlistAddress, nil); page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "Creator watchlist") {
		t.Fatal("watchlist page did not render")
	}
	const link = "https://x.com/example"
	values := url.Values{"action": {"follow"}, "value": {link}}
	if response := request(http.MethodPost, watchlistAddress, values); response.Code != http.StatusForbidden {
		t.Fatal("accepted a write without the page's token")
	}
	values.Set("csrf", form.csrf)
	if response := request(http.MethodPost, "not-local.example", values); response.Code != http.StatusForbidden {
		t.Fatal("accepted a write from an unexpected host")
	}
	if response := request(http.MethodPost, watchlistAddress, values); response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "@example") {
		t.Fatal("failed to render the added creator")
	}
	list, err := creatorSources(form.path)
	if err != nil || len(list) != 1 || list[0].URL != link {
		t.Fatalf("wrong saved list: %v, %v", list, err)
	}
	values.Set("action", "remove")
	values.Set("value", creatorButtonKey(link))
	if response := request(http.MethodPost, watchlistAddress, values); response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "Your watchlist is empty") {
		t.Fatal("failed to remove the creator")
	}
	form.check = func(string) error { return context.DeadlineExceeded }
	values.Set("action", "follow")
	values.Set("value", link)
	if response := request(http.MethodPost, watchlistAddress, values); response.Code != http.StatusOK ||
		!strings.Contains(response.Body.String(), "The feed timed out.") || !strings.Contains(response.Body.String(), "Your watchlist is empty") {
		t.Fatal("failed to report the timeout and leave the watchlist empty")
	}
}
