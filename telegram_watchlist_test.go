package main

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestCreatorWatchlistTelegramFollowAndRemove(t *testing.T) {
	ctx := context.Background()
	var reply map[string]any
	var checks int
	bot := watchlistBot{
		chatID: 42, watchlist: filepath.Join(t.TempDir(), "watchlist.json"), pending: make(map[string]pendingCreator),
		call: func(_ context.Context, method string, payload any, _ any) error {
			if method == "sendMessage" {
				reply = payload.(map[string]any)
			}
			return nil
		},
		check: func(string) (int, error) { checks++; return 3, nil },
	}
	post := func(text string, user, chat int64, kind string) {
		t.Helper()
		update := telegramUpdate{Message: &telegramMessage{From: telegramUser{user}, Chat: telegramChat{chat, kind}, Text: text}}
		if err := bot.handle(ctx, update, 0); err != nil {
			t.Fatal(err)
		}
	}
	click := func(data string, user int64) {
		t.Helper()
		payload, err := json.Marshal(map[string]any{"callback_query": map[string]any{
			"id": "1", "from": map[string]int64{"id": user}, "data": data,
			"message": map[string]any{"chat": map[string]any{"id": int64(42), "type": "private"}},
		}})
		if err != nil {
			t.Fatal(err)
		}
		var update telegramUpdate
		if err := json.Unmarshal(payload, &update); err != nil {
			t.Fatal(err)
		}
		if err := bot.handle(ctx, update, 0); err != nil {
			t.Fatal(err)
		}
	}
	count := func(want int) {
		t.Helper()
		list, err := creatorSources(bot.watchlist)
		if err != nil || len(list) != want {
			t.Fatalf("saved %d creators, want %d: %v", len(list), want, err)
		}
	}
	const profile = "https://x.com/example"
	post(profile, 7, 7, "private")
	post(profile, 42, 42, "group")
	if checks != 0 || reply != nil {
		t.Fatal("an unauthorized chat reached the watchlist UI")
	}
	post("/start", 42, 42, "private")
	buttons := reply["reply_markup"].(map[string]any)["inline_keyboard"].([][]telegramButton)
	if buttons[0][0].Text != "Add creator" {
		t.Fatalf("unexpected menu: %v", buttons)
	}
	post("https://127.0.0.1/feed.xml", 42, 42, "private")
	if checks != 0 {
		t.Fatal("a private URL reached the feed checker")
	}
	post(profile, 42, 42, "private")
	buttons = reply["reply_markup"].(map[string]any)["inline_keyboard"].([][]telegramButton)
	if checks != 1 || buttons[0][0].Text != "Follow" {
		t.Fatalf("feed preview did not return Follow: %v", reply)
	}
	count(0)
	click(buttons[0][0].Data, 7)
	count(0)
	click(buttons[0][0].Data, 42)
	count(1)
	post("https://twitter.com/Example?utm_source=link", 42, 42, "private")
	if checks != 1 || !strings.Contains(reply["text"].(string), "already following") {
		t.Fatalf("alternate URL created a duplicate: %v", reply)
	}
	post("/following", 42, 42, "private")
	buttons = reply["reply_markup"].(map[string]any)["inline_keyboard"].([][]telegramButton)
	click(buttons[0][0].Data, 42)
	count(0)
}

func TestCreatorFeedDialRejectsPrivateAddresses(t *testing.T) {
	for _, address := range []string{"127.0.0.1:80", "192.168.1.1:80", "[::1]:80", "100.64.0.1:80"} {
		connection, err := dialCreatorFeed(context.Background(), "tcp", address)
		if err == nil {
			connection.Close()
			t.Fatalf("connected to private address %s", address)
		}
		if !strings.Contains(err.Error(), "does not resolve to a public address") {
			t.Fatalf("address %s reached the network dialer: %v", address, err)
		}
	}
}
