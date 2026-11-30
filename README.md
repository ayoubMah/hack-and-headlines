# Hack & Headlines

A little Go bot that finds your next hackathon and gets the AI headlines to you before your coffee gets cold.

- **Paris first.** Find local meetups and European hackathons and conferences, ranked for Go, infrastructure, open source, and AI tooling.
- **Catch the changes.** See new and rescheduled events, with reminders for organizer-published application deadlines on Luma.
- **One quiet Telegram message.** Get the highlights at 08:00 Paris time. The full digest is saved as Markdown.

## Try it

With Go 1.24 or newer, run:

```sh
go run .
```

Go reads public feeds directly, including [HackTrack EU](https://github.com/lorenzopalaia/HackTrack-EU), [AI Lounge Paris](https://ai.lounge.ai/masterminds/meetups/paris), [Confs.tech](https://github.com/tech-conferences/conference-data), and [TLDR AI](https://tldr.tech/ai).

## Run it daily

For Telegram delivery, start a private chat with your bot. Create `~/.config/tech-digest/telegram.env` with mode `0600` and set `TECH_DIGEST_TELEGRAM_TOKEN` and `TECH_DIGEST_TELEGRAM_CHAT_ID`.

On a Linux server with systemd, run:

```sh
mkdir -p "$HOME/.local/bin" "$HOME/.config/systemd/user"
go build -o "$HOME/.local/bin/tech-digest" .
install -m 0644 deploy/tech-digest.service deploy/tech-digest.timer "$HOME/.config/systemd/user/"
systemctl --user daemon-reload
systemctl --user enable --now tech-digest.timer
systemctl --user start tech-digest.service
```

Read the full digest at `~/.local/state/tech-digest/latest.md`. To keep the timer running after you log out, use `loginctl enable-linger "$USER"`.

Follow only the people you choose with the [optional creator watchlist](docs/creator-watchlist.md).
