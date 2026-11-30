package main

import (
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"html/template"
	"log"
	"net/http"
	"slices"
	"sync"
	"time"
)

const watchlistAddress = "127.0.0.1:1210"

//go:embed watchlist.html
var watchlistHTML string

var watchlistTemplate = template.Must(template.New("watchlist").Funcs(template.FuncMap{
	"creatorKey": creatorButtonKey,
}).Parse(watchlistHTML))

type watchlistWeb struct {
	path  string
	csrf  string
	check func(string) error
	mu    sync.Mutex
}

func serveWatchlist(path string) error {
	var nonce [32]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	client := creatorClient()
	watchlist := &watchlistWeb{path: path, csrf: hex.EncodeToString(nonce[:]), check: func(link string) error {
		_, _, err := fetchCreatorFeed(client, link, "")
		return err
	}}
	server := &http.Server{
		Addr: watchlistAddress, Handler: watchlist, ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 10 * time.Second, WriteTimeout: 45 * time.Second, IdleTimeout: 30 * time.Second,
	}
	log.Printf("Creator watchlist form listening on http://%s", watchlistAddress)
	return server.ListenAndServe()
}

func (form *watchlistWeb) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	if request.Host != watchlistAddress && request.Host != "localhost:1210" {
		http.Error(response, "Unexpected host", http.StatusForbidden)
		return
	}
	if request.URL.Path != "/" {
		http.NotFound(response, request)
		return
	}
	response.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	response.Header().Set("Referrer-Policy", "no-referrer")
	response.Header().Set("X-Content-Type-Options", "nosniff")
	response.Header().Set("Cache-Control", "no-store")
	notice := ""
	switch request.Method {
	case http.MethodGet:
	case http.MethodPost:
		request.Body = http.MaxBytesReader(response, request.Body, 8192)
		if err := request.ParseForm(); err != nil || subtle.ConstantTimeCompare([]byte(request.PostForm.Get("csrf")), []byte(form.csrf)) != 1 {
			http.Error(response, "Open the watchlist page and try again.", http.StatusForbidden)
			return
		}
		notice = form.update(request.PostForm.Get("action"), request.PostForm.Get("value"))
	default:
		response.Header().Set("Allow", "GET, POST")
		http.Error(response, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	sources, err := creatorSources(form.path)
	if err != nil {
		log.Printf("watchlist form: %v", err)
		http.Error(response, "Could not read the watchlist.", http.StatusInternalServerError)
		return
	}
	response.Header().Set("Content-Type", "text/html; charset=utf-8")
	page := struct {
		CSRF, Notice string
		Sources      []creatorSource
	}{form.csrf, notice, sources}
	if err := watchlistTemplate.Execute(response, page); err != nil {
		log.Printf("watchlist form: %v", err)
	}
}

func (form *watchlistWeb) update(action, value string) string {
	form.mu.Lock()
	defer form.mu.Unlock()
	sources, err := creatorSources(form.path)
	if err != nil {
		return "Could not read the watchlist."
	}
	var result string
	switch action {
	case "follow":
		link := validLink(value)
		if _, err := creatorEndpoint(link); err != nil {
			return "Paste a public HTTPS profile, channel, or feed URL."
		}
		key := creatorButtonKey(link)
		if slices.ContainsFunc(sources, func(source creatorSource) bool { return creatorButtonKey(source.URL) == key }) {
			return "You're already following this source."
		}
		if err := form.check(link); err != nil {
			if creatorFeedTimedOut(err) {
				return "The feed timed out. Try Follow again in a moment."
			}
			return "Could not read a feed. Try a public creator page or the blog's RSS or Atom link."
		}
		source := creatorSource{Name: creatorLabel(link), URL: link}
		sources = append(sources, source)
		result = "Now following " + source.Name + "."
	case "remove":
		index := slices.IndexFunc(sources, func(source creatorSource) bool { return creatorButtonKey(source.URL) == value })
		if index < 0 {
			return "That source is already off your watchlist."
		}
		result = "Removed " + sources[index].Name + "."
		sources = slices.Delete(sources, index, index+1)
	default:
		return "Choose Follow or Remove."
	}
	if err := saveCreatorSources(form.path, sources); err != nil {
		log.Printf("watchlist form: %v", err)
		return "Could not save the watchlist."
	}
	return result
}
