package main

import (
	"bytes"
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
	token := os.Getenv("TECH_DIGEST_TELEGRAM_TOKEN")
	chat := os.Getenv("TECH_DIGEST_TELEGRAM_CHAT_ID")
	if token == "" && chat == "" {
		return nil
	}
	id, err := strconv.ParseInt(chat, 10, 64)
	if err != nil || id <= 0 || !telegramToken.MatchString(token) {
		return errors.New("Telegram delivery requires a bot token and a positive private chat ID")
	}
	if outputPath == "-" {
		return errors.New("Telegram delivery requires -out with a file path")
	}
	directory := filepath.Dir(outputPath)
	return sendTelegramOnce(directory, report, func(message string) error {
		return sendTelegram(token, id, message)
	})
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
	payload, err := json.Marshal(map[string]any{
		"chat_id":              chatID,
		"text":                 message,
		"parse_mode":           "HTML",
		"disable_notification": true,
		"link_preview_options": map[string]bool{"is_disabled": true},
	})
	if err != nil {
		return err
	}
	client := http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	response, err := client.Post("https://api.telegram.org/bot"+token+"/sendMessage", "application/json", bytes.NewReader(payload))
	if err != nil {
		// HTTP client errors may include the full URL, which contains the bot token.
		return errors.New("Telegram sendMessage request failed")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("Telegram sendMessage returned HTTP %d", response.StatusCode)
	}
	var result struct {
		OK bool `json:"ok"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 256<<10)).Decode(&result); err != nil || !result.OK {
		return errors.New("Telegram did not confirm delivery")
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
