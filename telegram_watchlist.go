package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type telegramButton struct {
	Text string `json:"text"`
	Data string `json:"callback_data"`
}

type telegramUser struct {
	ID int64 `json:"id"`
}

type telegramChat struct {
	ID   int64  `json:"id"`
	Type string `json:"type"`
}

type telegramMessage struct {
	Chat telegramChat `json:"chat"`
	From telegramUser `json:"from"`
	Date int64        `json:"date"`
	Text string       `json:"text"`
}

type telegramUpdate struct {
	ID       int64            `json:"update_id"`
	Message  *telegramMessage `json:"message"`
	Callback *struct {
		ID      string           `json:"id"`
		From    telegramUser     `json:"from"`
		Message *telegramMessage `json:"message"`
		Data    string           `json:"data"`
	} `json:"callback_query"`
}

type pendingCreator struct {
	source  creatorSource
	expires time.Time
}

type watchlistBot struct {
	call      func(context.Context, string, any, any) error
	check     func(string) (int, error)
	chatID    int64
	watchlist string
	pending   map[string]pendingCreator
}

func manageCreators(watchlist, output string) error {
	token, chatID, err := telegramCredentials()
	if err != nil {
		return err
	}
	if token == "" {
		return errors.New("creator management requires Telegram configuration")
	}
	client := creatorClient()
	api := newTelegramAPI(token, 35*time.Second)
	bot := watchlistBot{
		call: api.call, chatID: chatID, watchlist: watchlist, pending: make(map[string]pendingCreator),
		check: func(raw string) (int, error) {
			posts, _, err := fetchCreatorFeed(client, raw, "")
			return len(posts), err
		},
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return bot.listen(ctx, filepath.Join(filepath.Dir(output), "telegram-watchlist-offset"))
}

func (bot *watchlistBot) listen(ctx context.Context, offsetPath string) error {
	var webhook struct{ URL string }
	if err := bot.call(ctx, "getWebhookInfo", nil, &webhook); err != nil {
		return err
	}
	if webhook.URL != "" {
		return errors.New("the Telegram bot already has a webhook")
	}
	commands := []map[string]string{
		{"command": "start", "description": "Open the creator watchlist menu"},
		{"command": "follow", "description": "Add a creator from a public link"},
		{"command": "following", "description": "View or remove creators"},
	}
	if err := bot.call(ctx, "setMyCommands", map[string]any{
		"commands": commands, "scope": map[string]any{"type": "chat", "chat_id": bot.chatID},
	}, nil); err != nil {
		return err
	}
	var offset, acceptAfter int64
	data, err := os.ReadFile(offsetPath)
	if errors.Is(err, os.ErrNotExist) {
		acceptAfter = time.Now().Unix()
	} else if err != nil {
		return err
	} else {
		offset, err = strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
		if err != nil || offset < 0 {
			return errors.New("invalid Telegram watchlist cursor")
		}
	}
	log.Print("Telegram watchlist menu ready; listening for private messages")
	for ctx.Err() == nil {
		var updates []telegramUpdate
		err := bot.call(ctx, "getUpdates", map[string]any{
			"offset": offset, "timeout": 25, "limit": 20, "allowed_updates": []string{"message", "callback_query"},
		}, &updates)
		if err == nil {
			for _, update := range updates {
				if update.ID < offset {
					continue
				}
				if err = bot.handle(ctx, update, acceptAfter); err != nil {
					break
				}
				offset = update.ID + 1
				if err := writeDigest(offsetPath, strconv.FormatInt(offset, 10)+"\n"); err != nil {
					return err
				}
			}
		}
		if err != nil && ctx.Err() == nil {
			log.Printf("Telegram watchlist: %v", err)
			select {
			case <-ctx.Done():
			case <-time.After(5 * time.Second):
			}
		}
	}
	return nil
}

func (bot *watchlistBot) handle(ctx context.Context, update telegramUpdate, acceptAfter int64) error {
	if callback := update.Callback; callback != nil {
		if callback.From.ID != bot.chatID || callback.Message == nil || !bot.private(callback.Message.Chat) {
			return nil
		}
		// Acknowledge first so Telegram stops the spinner, even for expired buttons.
		_ = bot.call(ctx, "answerCallbackQuery", map[string]any{"callback_query_id": callback.ID}, nil)
		return bot.handleButton(ctx, callback.Data)
	}
	message := update.Message
	if message == nil || message.From.ID != bot.chatID || !bot.private(message.Chat) || message.Date < acceptAfter {
		return nil
	}
	text := strings.TrimSpace(message.Text)
	if text == "" {
		return nil
	}
	command, argument, _ := strings.Cut(text, " ")
	command, _, _ = strings.Cut(command, "@")
	switch {
	case command == "/start" || command == "/help":
		return bot.reply(ctx, "Manage the people in your morning digest. Paste a public creator link or choose an action.", [][]telegramButton{
			{{Text: "Add creator", Data: "add"}, {Text: "Following", Data: "list:0"}},
		})
	case command == "/following" || strings.EqualFold(text, "following"):
		return bot.list(ctx, 0)
	case command == "/follow" && strings.TrimSpace(argument) != "":
		return bot.preview(ctx, strings.TrimSpace(argument))
	case command == "/follow" || strings.EqualFold(text, "add creator") || strings.EqualFold(text, "add a creator"):
		return bot.addPrompt(ctx)
	case strings.HasPrefix(text, "https://") || strings.HasPrefix(text, "http://"):
		return bot.preview(ctx, text)
	default:
		return bot.reply(ctx, "Paste a public link to add a creator, or send /following to manage your list.", nil)
	}
}

func (bot *watchlistBot) private(chat telegramChat) bool {
	return chat.Type == "private" && chat.ID == bot.chatID
}

func (bot *watchlistBot) addPrompt(ctx context.Context) error {
	return bot.reply(ctx, "Paste an X or Instagram profile, a YouTube channel, or a blog link.", nil)
}

func (bot *watchlistBot) preview(ctx context.Context, raw string) error {
	link := validLink(raw)
	if _, err := creatorEndpoint(link); err != nil {
		return bot.reply(ctx, "Paste a public HTTPS profile, YouTube channel, or blog link.", nil)
	}
	list, err := creatorSources(bot.watchlist)
	if err != nil {
		return err
	}
	key := creatorButtonKey(link)
	if slices.ContainsFunc(list, func(item creatorSource) bool { return creatorButtonKey(item.URL) == key }) {
		return bot.reply(ctx, "You’re already following this source. Send /following to view your list.", nil)
	}
	count, err := bot.check(link)
	if err != nil {
		return bot.reply(ctx, "I couldn’t read a feed for that link. Check that it’s a public profile or try the blog’s RSS or Atom link.", nil)
	}
	now := time.Now()
	for key, item := range bot.pending {
		if now.After(item.expires) {
			delete(bot.pending, key)
		}
	}
	source := creatorSource{Name: creatorLabel(link), URL: link}
	bot.pending[key] = pendingCreator{source: source, expires: now.Add(10 * time.Minute)}
	return bot.reply(ctx, fmt.Sprintf("%s\nFeed verified (%d posts visible). Follow this creator?", source.Name, count), [][]telegramButton{
		{{Text: "Follow", Data: "follow:" + key}},
	})
}

func (bot *watchlistBot) handleButton(ctx context.Context, data string) error {
	action, key, _ := strings.Cut(data, ":")
	switch action {
	case "add":
		return bot.addPrompt(ctx)
	case "list":
		position, _ := strconv.Atoi(key)
		return bot.list(ctx, position)
	case "follow":
		pending, exists := bot.pending[key]
		if !exists || time.Now().After(pending.expires) {
			return bot.reply(ctx, "That Follow button expired. Paste the link again to add it.", nil)
		}
		list, err := creatorSources(bot.watchlist)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(list, func(item creatorSource) bool { return creatorButtonKey(item.URL) == key }) {
			if err := saveCreatorSources(bot.watchlist, append(list, pending.source)); err != nil {
				return err
			}
		}
		if err := bot.reply(ctx, "Now following "+pending.source.Name+". It’ll be checked on the next 30-minute poll.", nil); err != nil {
			return err
		}
		delete(bot.pending, key)
		return nil
	case "remove":
		list, err := creatorSources(bot.watchlist)
		if err != nil {
			return err
		}
		index := slices.IndexFunc(list, func(item creatorSource) bool { return creatorButtonKey(item.URL) == key })
		if index < 0 {
			return bot.reply(ctx, "That source is already off your watchlist.", nil)
		}
		name := list[index].Name
		if err := saveCreatorSources(bot.watchlist, slices.Delete(list, index, index+1)); err != nil {
			return err
		}
		return bot.reply(ctx, "Removed "+name+".", nil)
	default:
		return nil
	}
}

func (bot *watchlistBot) list(ctx context.Context, position int) error {
	list, err := creatorSources(bot.watchlist)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		return bot.reply(ctx, "Your watchlist is empty. Paste a creator link to start.", [][]telegramButton{{{Text: "Add creator", Data: "add"}}})
	}
	const pageSize = 8
	if position < 0 || position >= len(list) {
		position = 0
	}
	end := min(position+pageSize, len(list))
	var output strings.Builder
	fmt.Fprintf(&output, "Following %d creator sources (%d–%d)\n", len(list), position+1, end)
	var keyboard [][]telegramButton
	for _, source := range list[position:end] {
		fmt.Fprintf(&output, "\n• %s", excerpt(source.Name, 90))
		keyboard = append(keyboard, []telegramButton{{Text: "Remove " + excerpt(source.Name, 40), Data: "remove:" + creatorButtonKey(source.URL)}})
	}
	var navigation []telegramButton
	if position > 0 {
		navigation = append(navigation, telegramButton{Text: "Previous", Data: "list:" + strconv.Itoa(max(0, position-pageSize))})
	}
	if end < len(list) {
		navigation = append(navigation, telegramButton{Text: "Next", Data: "list:" + strconv.Itoa(end)})
	}
	keyboard = append(keyboard, append(navigation, telegramButton{Text: "Add creator", Data: "add"}))
	return bot.reply(ctx, output.String(), keyboard)
}

func saveCreatorSources(path string, sources []creatorSource) error {
	data, err := json.MarshalIndent(struct {
		Sources []creatorSource `json:"sources"`
	}{sources}, "", "  ")
	if err != nil {
		return err
	}
	return writeDigest(path, string(data)+"\n")
}

func (bot *watchlistBot) reply(ctx context.Context, text string, keyboard [][]telegramButton) error {
	payload := map[string]any{
		"chat_id": bot.chatID, "text": text, "disable_notification": true,
		"link_preview_options": map[string]bool{"is_disabled": true},
	}
	if len(keyboard) > 0 {
		payload["reply_markup"] = map[string]any{"inline_keyboard": keyboard}
	}
	return bot.call(ctx, "sendMessage", payload, nil)
}

func creatorButtonKey(raw string) string {
	endpoint, err := creatorEndpoint(raw)
	if err != nil {
		endpoint = raw
	}
	key := sha256.Sum256([]byte(normalizeLink(endpoint)))
	return hex.EncodeToString(key[:10])
}

func creatorLabel(raw string) string {
	u, _ := url.Parse(raw)
	path := strings.Trim(u.Path, "/")
	switch creatorHost(u) {
	case "x.com", "twitter.com":
		return "X · @" + path
	case "instagram.com":
		return "Instagram · @" + path
	case "youtube.com":
		return "YouTube · " + excerpt(path, 70)
	default:
		if path != "" {
			return "Blog · " + excerpt(creatorHost(u)+"/"+path, 70)
		}
		return "Blog · " + creatorHost(u)
	}
}
