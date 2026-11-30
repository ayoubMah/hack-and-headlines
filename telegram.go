package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var telegramToken = regexp.MustCompile(`^[0-9]+:[A-Za-z0-9_-]+$`)

func deliverTelegram(outputPath string, report digest) error {
	token, id, err := telegramCredentials()
	if err != nil || token == "" {
		return err
	}
	if outputPath == "-" {
		return errors.New("Telegram delivery requires -out with a file path")
	}
	directory := filepath.Dir(outputPath)
	return sendTelegramOnce(directory, report, func(message string) error {
		return sendTelegram(token, id, message)
	})
}

func telegramCredentials() (string, int64, error) {
	token := os.Getenv("TECH_DIGEST_TELEGRAM_TOKEN")
	chat := os.Getenv("TECH_DIGEST_TELEGRAM_CHAT_ID")
	if token == "" && chat == "" {
		return "", 0, nil
	}
	id, err := strconv.ParseInt(chat, 10, 64)
	if err != nil || id <= 0 || !telegramToken.MatchString(token) {
		return "", 0, errors.New("Telegram requires a bot token and a positive private chat ID")
	}
	return token, id, nil
}

func sendTelegramOnce(directory string, report digest, send func(string) error) error {
	date := report.now.Format(time.DateOnly)
	path := filepath.Join(directory, "telegram-history.json")
	history, err := readTelegramHistory(path, filepath.Join(directory, "telegram-sent-date"))
	if err != nil {
		return err
	}
	if history.SentOn == date {
		return nil
	}
	message := report.telegram(&history)
	if err := send(message); err != nil {
		return err
	}
	if err := history.save(path, report.now); err != nil {
		return err
	}
	log.Printf("Telegram digest sent for %s", date)
	return nil
}

func sendTelegram(token string, chatID int64, message string) error {
	api := newTelegramAPI(token, 10*time.Second)
	return api.call(context.Background(), "sendMessage", map[string]any{
		"chat_id":              chatID,
		"text":                 message,
		"parse_mode":           "HTML",
		"disable_notification": true,
		"link_preview_options": map[string]bool{"is_disabled": true},
	}, nil)
}

type telegramAPI struct {
	token  string
	client *http.Client
}

func newTelegramAPI(token string, timeout time.Duration) telegramAPI {
	return telegramAPI{token, &http.Client{
		Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}
}

func (api telegramAPI) call(ctx context.Context, method string, body any, output any) error {
	if body == nil {
		body = map[string]any{}
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.telegram.org/bot"+api.token+"/"+method, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("could not create Telegram %s request", method)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := api.client.Do(request)
	if err != nil {
		// HTTP client errors may include the full URL, which contains the bot token.
		return fmt.Errorf("Telegram %s request failed", method)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("Telegram %s returned HTTP %d", method, response.StatusCode)
	}
	var result struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&result); err != nil || !result.OK {
		return fmt.Errorf("Telegram did not confirm %s", method)
	}
	if output != nil && json.Unmarshal(result.Result, output) != nil {
		return fmt.Errorf("invalid Telegram %s response", method)
	}
	return nil
}

func (report digest) telegram(history *telegramHistory) string {
	var output strings.Builder
	fmt.Fprintf(&output, "<b>Tech digest · %s</b>\n", report.now.Format("02 Jan"))
	if len(report.unavailable) > 0 {
		output.WriteString("Some feeds are unavailable today.\n")
	}
	zone := report.now.Location()
	firstEdition := len(history.Events) == 0
	shown := make(map[string]bool)
	for _, alert := range report.deadlines {
		key := normalizeLink(alert.event.link)
		previous := history.Events[key]
		if shown[key] || previous.Deadline == alert.key() {
			continue
		}
		if len(shown) == 0 {
			output.WriteString("\n<b>Application deadlines</b>\n")
		}
		fmt.Fprintf(&output, "• <b>%s</b> · %s", alert.label(zone), telegramLink(alert.event))
		if previous.Date != "" && !previous.sameSchedule(alert.event) {
			fmt.Fprintf(&output, " · Updated · %s", previous.changedDate(alert.event, zone))
		}
		output.WriteByte('\n')
		history.remember(alert.event, report.now, alert.key())
		shown[key] = true
		if len(shown) == 3 {
			break
		}
	}
	report.writeTelegramEvents(&output, history, shown, "Paris area", 3, firstEdition, report.parisHackathons, report.parisEvents)
	report.writeTelegramEvents(&output, history, shown, "Elsewhere in Europe", 2, firstEdition, report.europeHackathons, report.europeConferences)
	if len(shown) == 0 {
		output.WriteString("\nNo new or rescheduled events in the available feeds.\n")
	}
	if history.Creators == nil {
		history.Creators = make(map[string]time.Time)
	}
	creatorCount := 0
	for _, post := range report.creators {
		key := normalizeLink(post.Link)
		if _, sent := history.Creators[key]; sent {
			continue
		}
		if creatorCount == 0 {
			output.WriteString("\n<b>People you follow</b>\n")
		}
		fmt.Fprintf(&output, "• %s · %s\n", telegramLink(entry{title: post.Title, link: post.Link}), html.EscapeString(excerpt(post.Creator, 45)))
		history.Creators[key] = report.now
		creatorCount++
		if creatorCount == 5 {
			break
		}
	}
	output.WriteString("\n<b>AI news</b>\n")
	for _, item := range report.news[:min(3, len(report.news))] {
		fmt.Fprintf(&output, "• %s · %s\n", telegramLink(item), html.EscapeString(item.source))
	}
	if report.newsletter != nil {
		fmt.Fprintf(&output, "• <a href=\"%s\">Latest TLDR AI edition</a>\n", html.EscapeString(report.newsletter.link))
	}
	if len(report.news) == 0 && report.newsletter == nil {
		output.WriteString("No recent items in the available feeds.\n")
	}
	return strings.TrimSpace(output.String())
}

func telegramLink(item entry) string {
	return fmt.Sprintf("<a href=\"%s\">%s</a>", html.EscapeString(item.link), html.EscapeString(excerpt(item.title, 115)))
}
