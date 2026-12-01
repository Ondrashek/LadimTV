package main

import (
	"errors"
	"net/http"
	"slices"
)

type channelPatch struct {
	Name           *string `json:"name"`
	Group          *string `json:"group"`
	Logo           *string `json:"logo"`
	NoLogo         *bool   `json:"noLogo"`
	EPG            *string `json:"epg"`
	Backup         *string `json:"backup"`
	Backups        *string `json:"backups"`
	Quality        *string `json:"quality"`
	Hidden         *bool   `json:"hidden"`
	Broken         *bool   `json:"broken"`
	Note           *string `json:"note"`
	Number         *int    `json:"number"`
	ResetNumbering bool    `json:"resetNumbering"`
}

func (p channelPatch) apply(e channelEdit) channelEdit {
	for _, field := range []struct{ src, dst *string }{
		{p.Name, &e.Name}, {p.Group, &e.Group}, {p.Logo, &e.Logo}, {p.EPG, &e.EPG}, {p.Backup, &e.Backup}, {p.Note, &e.Note},
	} {
		if field.src != nil {
			*field.dst = *field.src
		}
	}
	if p.Backups != nil {
		e.Backups = *p.Backups
		e.Backup = ""
	} else if p.Backup != nil {
		e.Backups = ""
	}
	if p.Quality != nil {
		e.Quality = *p.Quality
	}
	if p.Hidden != nil {
		e.Hidden = *p.Hidden
	}
	if p.NoLogo != nil {
		e.NoLogo = *p.NoLogo
	}
	if p.Broken != nil {
		e.Broken = *p.Broken
	}
	if p.Number != nil && *p.Number != e.Number {
		e.Number, e.Position = *p.Number, 0
		if e.Number > 0 {
			e.New = false
		}
	}
	if p.ResetNumbering {
		e.Order, e.Position = 0, 0
	}
	return e
}

func (a *app) patchChannels(ids []string, patch channelPatch) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	remaining := make(map[string]bool, len(ids))
	for _, id := range ids {
		remaining[id] = true
	}
	for _, id := range ids {
		for _, b := range patch.apply(a.state.Edits[id]).backupIDs() {
			if id == b {
				return errSelfBackup
			}
		}
	}
	next := a.state
	next.Edits = cloneEdits(next.Edits)

	for _, channel := range a.state.Channels {
		id := channel.ID
		if !remaining[id] {
			continue
		}
		delete(remaining, id)
		previous := next.Edits[id]
		edit := patch.apply(previous)

		if err := validateEdit(&edit); err != nil {
			return err
		}
		if err := validateBackups(next, id, edit, previous); err != nil {
			return err
		}
		if edit == (channelEdit{}) {
			delete(next.Edits, id)
		} else {
			next.Edits[id] = edit
		}
	}
	if len(remaining) > 0 {
		return errChannelMissing
	}
	// Reapply hiding after all edits, including batch targets.
	for _, id := range ids {
		for _, b := range next.Edits[id].backupIDs() {
			if !slices.Contains(a.state.Edits[id].backupIDs(), b) {
				if err := hideBackup(next, b); err != nil {
					return err
				}
			}
		}
	}
	if err := a.saveState(next); err != nil {
		return batchStoreError{err}
	}
	return nil
}

type batchStoreError struct{ error }

func (a *app) patchLineup(w http.ResponseWriter, r *http.Request) {
	var request struct {
		IDs   []string     `json:"ids"`
		Patch channelPatch `json:"patch"`
	}
	if err := decodeJSON(r.Body, &request, maxPlaylist); err != nil || len(request.IDs) == 0 || request.Patch == (channelPatch{}) {
		problem(w, 400, "Vyberte kanály a změny k uložení.")
		return
	}
	for _, id := range request.IDs {
		if !channelID.MatchString(id) {
			problem(w, 400, "Neplatný výběr kanálů.")
			return
		}
	}
	err := a.patchChannels(request.IDs, request.Patch)
	var storeError batchStoreError
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, errChannelMissing):
		problem(w, 409, "Seznam kanálů se změnil. Obnovte výběr a zkuste to znovu.")
	case errors.As(err, &storeError):
		internal(w, err)
	default:
		problem(w, 400, err.Error())
	}
}
