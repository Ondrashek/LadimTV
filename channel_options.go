package main

import (
	"errors"
	"strings"
)

func (e channelEdit) backupIDs() []string {
	if e.Backups != "" {
		return strings.Split(e.Backups, ",")
	}
	if e.Backup != "" {
		return []string{e.Backup}
	}
	return nil
}
func validateBackups(s state, id string, e, old channelEdit) error {
	seen := map[string]bool{}
	for _, b := range e.backupIDs() {
		if b == id {
			return errSelfBackup
		}
		if seen[b] || !channelID.MatchString(b) {
			return errInvalidBackup
		}
		seen[b] = true
		if !strings.Contains(","+strings.Join(old.backupIDs(), ",")+",", ","+b+",") {
			if err := hideBackup(s, b); err != nil {
				return err
			}
		}
	}
	return nil
}
func (e channelEdit) quality(global int) int {
	switch e.Quality {
	case "original":
		return 0
	case "ffmpeg":
		return -1
	case "720":
		return 720
	case "480":
		return 480
	}
	return global
}
func validateQuality(q string) error {
	switch q {
	case "", "original", "ffmpeg", "720", "480":
		return nil
	}
	return errors.New("Neplatná kvalita kanálu")
}
