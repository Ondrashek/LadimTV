package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	modeRelay      = "Přeposílání"
	modeFFmpeg     = "FFmpeg"
	modeDirect     = "Přímý stream"
	maxPlaybackLog = 256 << 10
)

type playbackInfo struct {
	Channel    string `json:"channel,omitempty"`
	Client     string `json:"client"`
	Mode       string `json:"mode"`
	Height     int    `json:"height,omitempty"`
	Encoder    string `json:"encoder,omitempty"`
	Device     string `json:"-"`
	LowLatency bool   `json:"-"`
}

type playbackLogEntry struct {
	playbackInfo
	Time    time.Time `json:"time"`
	Level   string    `json:"level"`
	Message string    `json:"message"`
}

type playbackLog struct {
	mu   sync.Mutex
	path string
	last playbackLogEntry
}

func (l *playbackLog) append(entry playbackLogEntry) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry.Time = time.Now()
	if previous := l.last; entry.Time.Sub(previous.Time) < 15*time.Second && previous.playbackInfo == entry.playbackInfo && previous.Level == entry.Level && previous.Message == entry.Message {
		return nil
	}
	if info, err := os.Stat(l.path); err == nil && info.Size() >= maxPlaybackLog {
		if err := os.Rename(l.path, l.path+".1"); err != nil {
			return err
		}
	}
	file, err := os.OpenFile(l.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	err = json.NewEncoder(file).Encode(entry)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		l.last = entry
	}
	return err
}

func (l *playbackLog) latest() ([]playbackLogEntry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	entries := make([]playbackLogEntry, 0)
	for _, path := range []string{l.path + ".1", l.path} {
		file, err := os.Open(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		scanner := bufio.NewScanner(file)
		for scanner.Scan() {
			var entry playbackLogEntry
			if json.Unmarshal(scanner.Bytes(), &entry) == nil {
				if !entry.Time.Before(time.Now().Add(-7 * 24 * time.Hour)) {
					entries = append(entries, entry)
				}
			}
		}
		file.Close()
		if err := scanner.Err(); err != nil {
			return nil, err
		}
	}
	slices.Reverse(entries)
	return entries[:min(len(entries), 100)], nil
}

func (l *playbackLog) clear() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	var removeErr error
	for _, path := range []string{l.path + ".1", l.path} {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			removeErr = errors.Join(removeErr, err)
		}
	}
	l.last = playbackLogEntry{}
	return removeErr
}

func (a *app) clearPlaybackLog(w http.ResponseWriter, _ *http.Request) {
	if err := a.play.journal.clear(); err != nil {
		internal(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

var addressInDiagnostic = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*://[^\s"'<>]+`)

func playbackDiagnostic(message string) string {
	message = addressInDiagnostic.ReplaceAllString(message, "[adresa]")
	message = strings.Join(strings.Fields(message), " ")
	characters := []rune(message)
	return string(characters[:min(len(characters), 750)])
}

func upstreamReason(err error) string {
	var requestError *url.Error
	if errors.As(err, &requestError) {
		err = requestError.Err
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return "vypršel časový limit zdroje"
	}
	return playbackDiagnostic(err.Error())
}

func (p *playbackManager) record(info playbackInfo, level, message string) {
	info.Channel = playbackDiagnostic(info.Channel)
	if err := p.journal.append(playbackLogEntry{playbackInfo: info, Level: level, Message: playbackDiagnostic(message)}); err != nil {
		log.Printf("zápis logu přehrávání: %v", err)
	}
}

func sourceLabel(index int) string {
	if index > 0 {
		return fmt.Sprintf("záložní zdroj %d", index)
	}
	return "hlavní zdroj"
}

func (a *app) getPlaybackLog(w http.ResponseWriter, _ *http.Request) {
	entries, err := a.play.journal.latest()
	if err != nil {
		internal(w, err)
		return
	}
	jsonResponse(w, 200, entries)
}

var browserPlaybackErrors = map[string]string{
	"network": "chyba připojení k médiu",
	"decode":  "prohlížeč nedokázal dekódovat médium",
	"format":  "nepodporovaný formát nebo kodek",
	"startup": "vypršel časový limit při spuštění",
	"stalled": "přehrávání se zastavilo",
	"video":   "běží pouze zvuk, bez obrazu",
	"ended":   "přehrávání neočekávaně skončilo",
	"player":  "chyba webového přehrávače",
}

func (a *app) reportPlaybackError(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Channel, Reason, Format string
		Status                  int
		Preview                 bool
	}
	if !webPlaybackID.MatchString(r.PathValue("web")) || decodeJSON(r.Body, &request, 4096) != nil {
		problem(w, 400, "neplatný záznam přehrávače")
		return
	}
	reason := browserPlaybackErrors[request.Reason]
	if reason == "" || (request.Preview && !a.authorized(r)) {
		problem(w, 400, "neplatný záznam přehrávače")
		return
	}
	s := a.snapshot()
	edit := s.Edits[request.Channel]
	if !edit.Hidden || request.Preview {
		for _, channel := range s.Channels {
			if channel.ID != request.Channel {
				continue
			}
			info := playbackInfo{Channel: firstValue(edit.Name, channel.Name), Client: "Web", Mode: modeRelay}
			if request.Preview {
				info.Client = "Náhled"
			}
			if request.Format == "compat" {
				info.Mode, info.Height = modeFFmpeg, edit.quality(s.Settings.StreamHeight)
				if info.Height == 0 {
					info.Height = 720
				}
			}
			if request.Status >= 400 && request.Status <= 599 {
				reason += fmt.Sprintf(" (HTTP %d)", request.Status)
			}
			a.play.record(info, "error", "Webový přehrávač: "+reason)
			break
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// Prune the two bounded files under the same lock used by writers.
func (l *playbackLog) prune(now time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	cutoff := now.Add(-7 * 24 * time.Hour)
	for _, path := range []string{l.path + ".1", l.path} {
		file, err := os.Open(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		var entries []playbackLogEntry
		stale := false
		scan := bufio.NewScanner(file)
		for scan.Scan() {
			var e playbackLogEntry
			if json.Unmarshal(scan.Bytes(), &e) == nil && !e.Time.Before(cutoff) {
				entries = append(entries, e)
			} else {
				stale = true
			}
		}
		file.Close()
		if err := scan.Err(); err != nil {
			return err
		}
		if !stale {
			continue
		}
		if len(entries) == 0 {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			continue
		}
		if err := atomicWrite(path, func(w io.Writer) error {
			enc := json.NewEncoder(w)
			for _, e := range entries {
				if err := enc.Encode(e); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}
func (a *app) pruneJournals(now time.Time) {
	if now.Sub(a.lastLogPrune) < time.Hour {
		return
	}
	a.lastLogPrune = now
	for _, l := range []*playbackLog{&a.play.journal, &a.seznamJournal} {
		if err := l.prune(now); err != nil {
			log.Printf("čištění logu: %v", err)
		}
	}
}
