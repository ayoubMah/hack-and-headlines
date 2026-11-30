# Creator watchlist

Follow selected people and get up to five fresh links in the existing Telegram digest. The watcher checks for posts every 30 minutes. Telegram still sends its single morning message.

## Add a creator from the private browser form

Install the `deploy/tech-digest-watchlist-ui.service` user unit and enable it after reloading systemd. The page listens on the VM's loopback address. Forward port `1210` over SSH and open `http://127.0.0.1:1210` on your computer. Paste a public profile, channel, or blog URL and click **Follow**. Use **Remove** next to a saved source to stop following it.

## Add a creator from Telegram

Open the private chat where the digest arrives and send `/start`. Tap **Add creator**, paste a public creator URL, and tap **Follow** after the bot verifies the feed. You can also paste the link directly. Use `/following` to view or remove sources.

To enable the controls, install `deploy/tech-digest-telegram.service` alongside the user units below, reload systemd, and run `systemctl --user enable --now tech-digest-telegram.service`. The bot accepts commands from the configured private chat. If another service already receives updates for your digest bot, give the manager its own token and private chat and store them with the same variable names in `~/.config/tech-digest/telegram-manager.env` (mode `0600`).

## Edit the watchlist file

Create `~/.config/tech-digest/watchlist.json` with mode `0600`. Use the public profile, channel, or feed URL. Keep this file in your home configuration directory.

```json
{
  "sources": [
    {"name": "A blog", "url": "https://example.com/feed.xml"}
  ]
}
```

- YouTube channel IDs and YouTube channel pages with a feed link or channel ID use the native Atom feeds. Blogs may supply a direct RSS or Atom link or a homepage that advertises a same-site feed.
- X and Instagram profile URLs use RSSHub at `http://127.0.0.1:1200`. Set up the X and Instagram routes and bind the instance to loopback. These routes depend on what each platform serves from your host. [RSSHub](https://github.com/DIYgod/RSSHub)

## Enable the watcher

Install the current binary as described in the README, then install the updated digest service and the watcher units.

```sh
install -m 0644 deploy/tech-digest.service deploy/tech-digest-creators.service deploy/tech-digest-creators.timer "$HOME/.config/systemd/user/"
systemctl --user daemon-reload
systemctl --user start tech-digest-creators.service
systemctl --user enable --now tech-digest-creators.timer
journalctl --user -u tech-digest-creators.service -n 20
```

The first check records the existing feed and includes posts published in the last 24 hours. Later checks remember new posts for the morning digest, even when they rotate off a source's feed between digests. Telegram delivery history prevents re-sends. A failed feed check keeps previously collected posts.
