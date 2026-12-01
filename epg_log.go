package main

import (
	"log"
	"net/http"
	"time"
)

// Separate on-disk journal, sharing the bounded, synchronized log storage.
// Client carries the trigger (manual/automatic); the HTTP schema names it explicitly.
type epgLogEntry struct {
	Time    time.Time `json:"time"`
	Trigger string    `json:"trigger"`
	Level   string    `json:"level"`
	Message string    `json:"message"`
}

func (a *app) recordSeznam(trigger, level, message string) {
	message = playbackDiagnostic(message)
	a.seznamProgress.Store(message)
	if err := a.seznamJournal.append(playbackLogEntry{playbackInfo: playbackInfo{Client: trigger, Mode: "Seznam.cz"}, Level: level, Message: message}); err != nil {
		log.Printf("zápis logu EPG: %v", err)
	}
}

func (a *app) getEPGLog(w http.ResponseWriter, _ *http.Request) {
	entries, err := a.seznamJournal.latest()
	if err != nil {
		internal(w, err)
		return
	}
	result := make([]epgLogEntry, 0, len(entries))
	for _, e := range entries {
		result = append(result, epgLogEntry{Time: e.Time, Trigger: e.Client, Level: e.Level, Message: e.Message})
	}
	jsonResponse(w, 200, result)
}

func (a *app) clearEPGLog(w http.ResponseWriter, _ *http.Request) {
	if err := a.seznamJournal.clear(); err != nil {
		internal(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
