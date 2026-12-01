package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

type backupFile struct {
	Name string    `json:"name"`
	Size int64     `json:"size"`
	Time time.Time `json:"time"`
}

type archiveData struct {
	Version int   `json:"version"`
	Data    state `json:"data"`
}

const backupTimeFormat = "20060102T150405.000000000Z"

var backupName = regexp.MustCompile(`^LadimTV-\d{8}T\d{6}\.\d{9}Z-(auto|pred-obnovou)\.zip$`)
var channelID = regexp.MustCompile(`^[a-f0-9]{24}$`)
var tokenPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

func writeBackup(output io.Writer, s state) error {
	s.Guides = nil
	s.LastAttempt = time.Time{}
	s.LastGuideAttempt = time.Time{}
	s.LastSeznamAttempt = time.Time{}
	z := zip.NewWriter(output)
	file, err := z.Create("ladimtv.json")
	if err != nil {
		return err
	}
	if err := json.NewEncoder(file).Encode(archiveData{1, s}); err != nil {
		return err
	}
	return z.Close()
}

func readBackup(data []byte) (state, error) {
	var backup archiveData
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(z.File) != 1 || z.File[0].Name != "ladimtv.json" || z.File[0].UncompressedSize64 > maxState {
		return state{}, errors.New("vyberte platnou zálohu LadímTV ve formátu ZIP")
	}
	input, err := z.File[0].Open()
	if err != nil {
		return state{}, errors.New("zálohu nelze otevřít")
	}
	defer input.Close()
	if err := decodeJSON(input, &backup, maxState); err != nil || backup.Version != 1 {
		return state{}, errors.New("neplatná data nebo nepodporovaná verze zálohy")
	}
	s := backup.Data
	if err := validateSettings(&s.Settings); err != nil {
		return state{}, err
	}
	normalizePlaybackSettings(&s.Settings)
	if !tokenPattern.MatchString(s.PlayerToken) {
		return state{}, errors.New("neplatný klíč přehrávače v záloze")
	}
	seen := map[string]bool{}
	for _, ch := range s.Channels {
		u, err := url.Parse(ch.URL)
		if !channelID.MatchString(ch.ID) || seen[ch.ID] || err != nil || u.Host == "" || !u.IsAbs() || strings.ContainsAny(ch.URL, "\r\n\t") {
			return state{}, errors.New("neplatný záznam kanálu v záloze")
		}
		seen[ch.ID] = true
		for _, extra := range ch.Extra {
			if !strings.HasPrefix(extra, "#") {
				return state{}, errors.New("neplatný záznam kanálu v záloze")
			}
		}
	}
	for id, edit := range s.Edits {
		if !channelID.MatchString(id) {
			return state{}, errors.New("neplatný identifikátor kanálu v záloze")
		}
		if err := validateEdit(&edit); err != nil {
			return state{}, err
		}
		if edit.Backup != "" && edit.Backups == "" {
			edit.Backups = edit.Backup
			edit.Backup = ""
		}
		s.Edits[id] = edit
	}
	s.Guides = nil
	s.LastAttempt = time.Time{}
	s.LastGuideAttempt = time.Time{}
	s.LastSeznamAttempt = time.Time{}
	return s, nil
}

func (a *app) backups() ([]backupFile, error) {
	entries, err := os.ReadDir(filepath.Join(a.dir, "backups"))
	if err != nil {
		return nil, err
	}
	result := make([]backupFile, 0, len(entries))
	for _, entry := range entries {
		if !backupName.MatchString(entry.Name()) || !entry.Type().IsRegular() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return nil, err
		}
		stamp := strings.Split(entry.Name(), "-")[1]
		when, err := time.Parse(backupTimeFormat, stamp)
		if err == nil {
			result = append(result, backupFile{entry.Name(), info.Size(), when})
		}
	}
	slices.Reverse(result) // ReadDir sorts by name, which begins with the timestamp.
	return result, nil
}

func (a *app) saveBackup(s state, kind string) error {
	name := "LadimTV-" + time.Now().UTC().Format(backupTimeFormat) + "-" + kind + ".zip"
	dir := filepath.Join(a.dir, "backups")
	if err := atomicWrite(filepath.Join(dir, name), func(w io.Writer) error { return writeBackup(w, s) }); err != nil {
		return err
	}
	files, err := a.backups()
	if err != nil {
		return err
	}
	for _, old := range files[min(len(files), s.Settings.BackupKeep):] {
		if err := os.Remove(filepath.Join(dir, old.Name)); err != nil {
			return err
		}
	}
	return nil
}

func (a *app) dailyBackup() error {
	a.backupJob.Lock()
	defer a.backupJob.Unlock()
	s := a.snapshot()
	if !s.Settings.BackupDaily || s.Settings.PlaylistURL == "" {
		return nil
	}
	files, err := a.backups()
	if err != nil {
		return err
	}
	for _, file := range files {
		if strings.HasSuffix(file.Name, "-auto.zip") && time.Since(file.Time) < 24*time.Hour {
			return nil
		}
	}
	return a.saveBackup(s, "auto")
}

func (a *app) restore(s state) error {
	if !a.job.TryLock() {
		return errRefreshRunning
	}
	defer a.job.Unlock()
	a.backupJob.Lock()
	defer a.backupJob.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.saveBackup(a.state, "pred-obnovou"); err != nil {
		return err
	}
	s.Guides = map[string]guideCache{}
	for _, g := range s.Settings.allGuides() {
		if old, found := a.state.Guides[sourceID(g)]; found {
			s.Guides[sourceID(g)] = old
		}
	}
	if err := a.saveState(s); err != nil {
		return err
	}
	a.generation++
	return nil
}
