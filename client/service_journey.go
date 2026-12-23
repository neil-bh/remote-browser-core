package main

// The browser journey: what happens in the RBV Browser, whoever does it.
//
// internal/rbv watches the browser (journey_watch.go) and turns it into lines (journey.go). This file decides who did
// each thing (the agent, when the server was sending to the browser through the relay or had just asked to change a page;
// otherwise you), keeps the list (in memory and in journey.jsonl next to the settings, for JourneyDays), puts the
// highlights on Home, and serves the full list to the Journey page, to an export, and to the agent (rbv journey).

import (
	"bufio"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"rbvcontrol/internal/rbv"
)

const journeyMax = 5000 // lines kept in memory (and on disk)

type journeyBook struct {
	mu       sync.Mutex
	list     []rbv.JourneyEntry // oldest first; each line's newest version
	idx      map[int64]int
	onHome   map[int64]bool
	j        *rbv.Journey
	watching bool
}

func (s *CDPService) journeyPath() string {
	return filepath.Join(filepath.Dir(s.path), "journey.jsonl")
}

// initJourney loads the saved journey and starts watching the RBV Browser.
func (s *CDPService) initJourney() {
	b := &s.jr
	b.idx, b.onHome = map[int64]int{}, map[int64]bool{}
	b.j = &rbv.Journey{Who: s.whoDid, Emit: s.onJourney}
	s.loadJourney()
	go s.watchJourney()
}

// whoDid credits a browser event to the agent when the server was sending to the browser just before it, had just asked
// to change a page, or had asked to open this very address (pages can take a while to load); otherwise to the person
// at the laptop. It is a judgement from timing, not a certainty.
func (s *CDPService) whoDid(at time.Time, addr string) string {
	s.mu.Lock()
	r := s.relay
	s.mu.Unlock()
	if r != nil {
		if ls := r.LastSent(); !ls.IsZero() && at.Sub(ls) < 3*time.Second && ls.Sub(at) < 500*time.Millisecond {
			return "agent"
		}
	}
	s.acc.mu.Lock()
	act, cmd, arg := s.acc.lastActAt, s.acc.lastAct, s.acc.lastActArg
	s.acc.mu.Unlock()
	if act.IsZero() || at.Before(act.Add(-time.Second)) {
		return "you"
	}
	if at.Sub(act) < 10*time.Second {
		return "agent"
	}
	if cmd == "goto" && at.Sub(act) < 90*time.Second && sameAddress(arg, addr) {
		return "agent"
	}
	return "you"
}

// sameAddress: the page the agent asked for, give or take a trailing slash, fragment or redirect within the same site.
func sameAddress(asked, got string) bool {
	a, err1 := url.Parse(asked)
	g, err2 := url.Parse(got)
	if err1 != nil || err2 != nil || a.Host == "" {
		return false
	}
	return strings.EqualFold(strings.TrimPrefix(a.Host, "www."), strings.TrimPrefix(g.Host, "www.")) &&
		strings.TrimSuffix(a.Path, "/") == strings.TrimSuffix(g.Path, "/")
}

func subject(who string) string {
	if who != "you" {
		return agentStart()
	}
	return "You"
}

var homeKind = map[string]string{"tab-open": "tabopen", "tab-close": "tabclose", "site": "site", "signin": "signin", "download-done": "download"}

func (s *CDPService) onJourney(e rbv.JourneyEntry) {
	b := &s.jr
	b.mu.Lock()
	if i, ok := b.idx[e.ID]; ok {
		b.list[i] = e
	} else {
		b.idx[e.ID] = len(b.list)
		b.list = append(b.list, e)
		if len(b.list) > journeyMax {
			b.trimLocked()
		}
	}
	home := e.Highlight && !b.onHome[e.ID]
	if home {
		b.onHome[e.ID] = true
	}
	b.mu.Unlock()

	s.persistJourney(e)
	if s.emit != nil {
		s.emit("journey", e)
	}
	if !home {
		return
	}
	// the agent's own "goto" is already on Home as "Opened a page"; the page it leads to is not listed twice.
	if e.Who == "agent" && (e.Kind == "site" || e.Kind == "tab-open") {
		s.acc.mu.Lock()
		dup := s.acc.lastAct == "goto" && time.Since(s.acc.lastActAt) < 90*time.Second && sameAddress(s.acc.lastActArg, e.URL)
		s.acc.mu.Unlock()
		if dup {
			return
		}
	}
	detail := e.URL
	if e.Title != "" && e.Kind != "download-done" {
		detail = e.Title + " · " + e.URL
	}
	if e.Kind == "signin" {
		detail = "a password form was sent (RBV Control never keeps or sends the password)"
		if e.Site != "" {
			detail = e.Title + " · " + detail
		}
	}
	s.addActivityWho(homeKind[e.Kind], subject(e.Who)+" "+e.Text, strings.Trim(detail, " ·"), e.Who)
}

// trimLocked drops the oldest lines beyond journeyMax. Called with b.mu held.
func (b *journeyBook) trimLocked() {
	drop := len(b.list) - journeyMax
	for _, e := range b.list[:drop] {
		delete(b.idx, e.ID)
		delete(b.onHome, e.ID)
	}
	b.list = append([]rbv.JourneyEntry(nil), b.list[drop:]...)
	for i, e := range b.list {
		b.idx[e.ID] = i
	}
}

func (s *CDPService) persistJourney(e rbv.JourneyEntry) {
	if s.GetConnSettings().JourneyDays <= 0 {
		return
	}
	line, _ := json.Marshal(e)
	f, err := os.OpenFile(s.journeyPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	f.Write(append(line, '\n'))
	f.Close()
}

// loadJourney reads journey.jsonl (each line's newest version, within JourneyDays) and writes it back compacted.
func (s *CDPService) loadJourney() {
	days := s.GetConnSettings().JourneyDays
	path := s.journeyPath()
	if days <= 0 {
		os.Remove(path)
		return
	}
	f, err := os.Open(path)
	if err != nil {
		return
	}
	cut := time.Now().AddDate(0, 0, -days)
	var order []int64
	by := map[int64]rbv.JourneyEntry{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var e rbv.JourneyEntry
		if json.Unmarshal(sc.Bytes(), &e) != nil || e.ID == 0 {
			continue
		}
		if e.Who != "" && e.Who != "you" { // older files used another name for the agent
			e.Who = "agent"
		}
		if _, ok := by[e.ID]; !ok {
			order = append(order, e.ID)
		}
		by[e.ID] = e
	}
	f.Close()
	b := &s.jr
	b.mu.Lock()
	var maxID int64
	for _, id := range order {
		e := by[id]
		if id > maxID {
			maxID = id
		}
		if e.At.Before(cut) {
			continue
		}
		b.idx[id] = len(b.list)
		b.list = append(b.list, e)
		b.onHome[id] = true // already shown in an earlier run
	}
	if len(b.list) > journeyMax {
		b.trimLocked()
	}
	keep := append([]rbv.JourneyEntry(nil), b.list...)
	b.mu.Unlock()
	b.j.SetNextID(maxID)
	tmp := path + ".tmp"
	if out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600); err == nil {
		w := bufio.NewWriter(out)
		for _, e := range keep {
			line, _ := json.Marshal(e)
			w.Write(append(line, '\n'))
		}
		w.Flush()
		out.Close()
		os.Rename(tmp, path)
	}
}

// watchJourney follows the RBV Browser whenever it is running and recording is on.
func (s *CDPService) watchJourney() {
	for {
		c := s.GetConnSettings()
		if !c.Journey || s.IsQuitting() {
			time.Sleep(2 * time.Second)
			continue
		}
		ctx, cancel := context.WithCancel(context.Background())
		go func(port int) { // stop when recording is switched off or the port changes
			for ctx.Err() == nil {
				time.Sleep(2 * time.Second)
				if n := s.GetConnSettings(); !n.Journey || n.LocalPort != port {
					cancel()
				}
			}
		}(c.LocalPort)
		started := time.Now()
		err := rbv.WatchBrowser(ctx, c.LocalPort, func(ev rbv.BrowserEvent) {
			s.jr.mu.Lock()
			first := !s.jr.watching
			s.jr.watching = true
			s.jr.mu.Unlock()
			if first {
				s.log("info", "journey", "recording what happens in the RBV Browser")
			}
			s.jr.j.Handle(ev)
		})
		cancel()
		s.jr.j.Reset()
		s.jr.mu.Lock()
		was := s.jr.watching
		s.jr.watching = false
		s.jr.mu.Unlock()
		if was {
			msg := "stopped recording (the RBV Browser closed)"
			if err == nil {
				msg = "stopped recording"
			}
			s.log("info", "journey", "%s", msg)
		}
		if time.Since(started) < 3*time.Second {
			time.Sleep(3 * time.Second)
		}
	}
}

// JourneyState is the Journey page's header.
type JourneyState struct {
	On       bool   `json:"on"`
	Watching bool   `json:"watching"`
	Days     int    `json:"days"`
	File     string `json:"file"`
	Count    int    `json:"count"`
	Oldest   string `json:"oldest"`
}

func (s *CDPService) GetJourneyState() JourneyState {
	c := s.GetConnSettings()
	b := &s.jr
	b.mu.Lock()
	defer b.mu.Unlock()
	st := JourneyState{On: c.Journey, Watching: b.watching, Days: c.JourneyDays, File: s.journeyPath(), Count: len(b.list)}
	if len(b.list) > 0 {
		st.Oldest = b.list[0].At.Format(time.RFC3339)
	}
	return st
}

// GetJourney is the whole list, oldest first.
func (s *CDPService) GetJourney() []rbv.JourneyEntry {
	b := &s.jr
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]rbv.JourneyEntry(nil), b.list...)
}

// ClearJourney empties the list and its file.
func (s *CDPService) ClearJourney() {
	b := &s.jr
	b.mu.Lock()
	b.list, b.idx, b.onHome = nil, map[int64]int{}, map[int64]bool{}
	b.mu.Unlock()
	os.Remove(s.journeyPath())
	s.log("info", "journey", "the browser journey was cleared")
}

// ExportJourney saves the list as a CSV file the user picks.
func (s *CDPService) ExportJourney() (string, error) {
	if s.saveDialog == nil {
		return "", errors.New("saving is not available yet")
	}
	path, err := s.saveDialog("rbv-journey-" + time.Now().Format("2006-01-02") + ".csv")
	if err != nil || path == "" {
		return "", err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	defer f.Close()
	w := csv.NewWriter(f)
	w.Write([]string{"time", "who", "what", "tab", "site", "title", "address"})
	for _, e := range s.GetJourney() {
		w.Write([]string{e.At.Local().Format("2006-01-02 15:04:05"), subject(e.Who), e.Text, strconv.Itoa(e.Tab), e.Site, e.Title, e.URL})
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return "", err
	}
	s.log("info", "journey", "exported to %s", path)
	return path, nil
}

// journeyControl answers rbv journey (through the gate, only while the agent is allowed in).
func (s *CDPService) journeyControl(q url.Values) (int, any) {
	st := s.GetAccess()
	if !st.Granted {
		access := st.Mode
		if access != "off" {
			access = "ask"
		}
		return 403, map[string]any{"app": "RBV Control", "access": access, "message": rbv.RefusalText(access)}
	}
	if !s.GetConnSettings().Journey {
		return 200, map[string]any{"app": "RBV Control", "access": "granted", "on": false, "entries": []any{}}
	}
	n, _ := strconv.Atoi(q.Get("n"))
	if n <= 0 {
		n = 30
	}
	if n > 500 {
		n = 500
	}
	all := s.GetJourney()
	if len(all) > n {
		all = all[len(all)-n:]
	}
	type line struct {
		At    string `json:"at"`
		Who   string `json:"who"`
		Text  string `json:"text"`
		Tab   int    `json:"tab,omitempty"`
		Title string `json:"title,omitempty"`
		URL   string `json:"url,omitempty"`
	}
	out := make([]line, 0, len(all))
	for _, e := range all {
		out = append(out, line{At: e.At.Local().Format("2006-01-02 15:04:05"), Who: e.Who, Text: e.Text, Tab: e.Tab, Title: e.Title, URL: e.URL})
	}
	return 200, map[string]any{"app": "RBV Control", "access": "granted", "on": true, "entries": out, "note": fmt.Sprintf("who is judged from timing: %q when the server was driving the browser", "agent")}
}
