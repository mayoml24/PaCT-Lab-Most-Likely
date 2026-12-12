package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

//go:embed index.html
var page string
var cats = []string{"Most likely to win a Nobel Prize", "Most likely to survive entirely on coffee", "Most likely to become an accidental celebrity", "Most likely to befriend everyone at a conference", "Most likely to turn a five-minute question into a 30-minute discussion", "Most likely to survive a zombie apocalypse", "Most likely to turn a Christmas party into a research study", "Most likely to have a secret talent", "Most likely to start a new project before finishing the current one", "Most likely to make everyone laugh"}

type Player struct {
	Name       string `json:"name"`
	Contestant bool   `json:"contestant"`
}
type Choice struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}
type Result struct {
	Name  string `json:"name"`
	Votes int    `json:"votes"`
}
type History struct {
	Question string   `json:"question"`
	Winners  []string `json:"winners"`
}
type Request struct {
	Action, ID, Key, Name, Target string
	Contestant                    bool
	Categories                    []string
	Duration                      int
}

var mu sync.Mutex
var players = map[string]Player{}
var votes = map[string]string{}
var history = []History{}
var phase = "lobby"
var round = -1
var duration = 30
var deadline int64
var key, join string

func choices() []Choice {
	a := []Choice{}
	for id, p := range players {
		if p.Contestant {
			a = append(a, Choice{id, p.Name})
		}
	}
	sort.Slice(a, func(i, j int) bool { return strings.ToLower(a[i].Name) < strings.ToLower(a[j].Name) })
	return a
}
func results() []Result {
	a := []Result{}
	for _, p := range choices() {
		n := 0
		for _, v := range votes {
			if v == p.ID {
				n++
			}
		}
		a = append(a, Result{p.Name, n})
	}
	sort.SliceStable(a, func(i, j int) bool { return a[i].Votes > a[j].Votes })
	return a
}
func expire() {
	if phase == "voting" && deadline > 0 && time.Now().Unix() >= deadline {
		phase = "closed"
	}
}
func respond(w http.ResponseWriter, v any, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
func state(w http.ResponseWriter, r *http.Request) {
	mu.Lock()
	defer mu.Unlock()
	expire()
	id := r.URL.Query().Get("id")
	admin := r.URL.Query().Get("key") == key
	var me any
	if p, ok := players[id]; ok {
		me = p
	}
	_, voted := votes[id]
	q := ""
	if round >= 0 && round < len(cats) && phase != "finished" {
		q = cats[round]
	}
	res := []Result{}
	if phase == "results" {
		res = results()
	}
	h := []History{}
	if phase == "finished" {
		h = history
	}
	d := map[string]any{"admin": admin, "phase": phase, "round": round, "total": len(cats), "question": q, "players": choices(), "joined": len(players), "me": me, "voted": voted, "count": len(votes), "deadline": deadline, "join": join, "results": res, "history": h}
	if admin {
		d["categories"] = cats
		d["duration"] = duration
	}
	respond(w, d, 200)
}
func apply(d Request) string {
	expire()
	p, exists := players[d.ID]
	switch d.Action {
	case "join":
		n := strings.TrimSpace(d.Name)
		if n == "" || len([]rune(n)) > 45 {
			return "Enter a name (1–45 characters)."
		}
		if exists {
			return "Already joined"
		}
		for _, x := range players {
			if strings.EqualFold(x.Name, n) {
				return "Name already in use; add an initial."
			}
		}
		players[d.ID] = Player{n, d.Contestant && phase == "lobby"}
	case "opt":
		if !exists || phase != "lobby" {
			return "Registration has closed"
		}
		p.Contestant = d.Contestant
		players[d.ID] = p
	case "vote":
		if phase != "voting" || !exists {
			return "Voting is closed or you have not joined"
		}
		if _, ok := votes[d.ID]; ok {
			return "Already voted"
		}
		if !players[d.Target].Contestant {
			return "Invalid contestant"
		}
		votes[d.ID] = d.Target
	default:
		if d.Key != key {
			return "Host access required"
		}
		switch d.Action {
		case "configure":
			if phase != "lobby" || len(d.Categories) < 1 || len(d.Categories) > 100 || d.Duration < 0 || d.Duration > 600 {
				return "Invalid settings"
			}
			for _, c := range d.Categories {
				if len(c) == 0 || len([]rune(c)) > 250 {
					return "Invalid category"
				}
			}
			cats = d.Categories
			duration = d.Duration
		case "remove":
			if phase != "lobby" {
				return "Contestants can only be removed before the game"
			}
			if p, ok := players[d.Target]; ok {
				p.Contestant = false
				players[d.Target] = p
			}
		case "next":
			if phase != "lobby" && phase != "results" {
				return "Reveal current round first"
			}
			if len(choices()) == 0 {
				return "At least one contestant must join"
			}
			round++
			votes = map[string]string{}
			deadline = 0
			if round >= len(cats) {
				phase = "finished"
			} else {
				phase = "voting"
				if duration > 0 {
					deadline = time.Now().Unix() + int64(duration)
				}
			}
		case "reveal":
			if phase != "voting" && phase != "closed" {
				return "No active round"
			}
			phase = "results"
			res := results()
			win := []string{}
			for _, x := range res {
				if x.Votes > 0 && x.Votes == res[0].Votes {
					win = append(win, x.Name)
				}
			}
			history = append(history, History{cats[round], win})
		case "reset":
			players = map[string]Player{}
			votes = map[string]string{}
			history = []History{}
			phase = "lobby"
			round = -1
			deadline = 0
		default:
			return "Unknown action"
		}
	}
	return ""
}
func api(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		respond(w, map[string]string{"error": "POST required"}, 405)
		return
	}
	var d Request
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&d) != nil || len(d.ID) < 1 || len(d.ID) > 100 {
		respond(w, map[string]string{"error": "Invalid request"}, 400)
		return
	}
	for _, c := range d.ID {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
			respond(w, map[string]string{"error": "Invalid session"}, 400)
			return
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if e := apply(d); e != "" {
		respond(w, map[string]string{"error": e}, 400)
	} else {
		respond(w, map[string]bool{"ok": true}, 200)
	}
}
func main() {
	key = os.Getenv("AWARDS_HOST_KEY")
	if len(key) < 16 {
		panic("Set AWARDS_HOST_KEY to a private password of at least 16 characters")
	}
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	join = os.Getenv("RENDER_EXTERNAL_URL")
	if join == "" {
		join = os.Getenv("AWARDS_JOIN_URL")
	}
	if join == "" {
		join = "http://localhost:" + port
	}
	http.HandleFunc("/state", state)
	http.HandleFunc("/api", api)
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Referrer-Policy", "no-referrer")
		fmt.Fprint(w, page)
	})
	fmt.Println(http.ListenAndServe(":"+port, nil))
}
