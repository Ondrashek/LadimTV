package main

import (
	"net/http"
	"time"
)

const viewerCookie = "ladimtv_viewer"

type viewerSession struct {
	pin     string
	expires time.Time
}

func (a *app) canWatch(r *http.Request) bool {
	if a.authorized(r) {
		return true
	}
	cookie, err := r.Cookie(viewerCookie)
	if err != nil {
		return false
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	s := a.viewers[cookie.Value]
	return s.expires.After(time.Now()) && secureEqual(s.pin, a.state.Settings.PlayerPIN)
}

func (a *app) viewOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !a.canWatch(r) {
			problem(w, 401, "Přihlaste se ke sledování.")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !mutation(r) {
			problem(w, 403, "Neplatný požadavek.")
			return
		}
		next(w, r)
	}
}

func (a *app) watchSession(w http.ResponseWriter, r *http.Request) {
	jsonResponse(w, 200, map[string]bool{
		"authenticated": a.canWatch(r), "admin": a.authorized(r),
		"transcoding": a.play.ffmpeg != "", "webTranscode": a.snapshot().Settings.WebTranscode,
	})
}

func (a *app) viewerLogin(w http.ResponseWriter, r *http.Request) {
	if !mutation(r) {
		problem(w, 403, "Neplatný požadavek.")
		return
	}
	var input struct {
		PIN string `json:"pin"`
	}
	if err := decodeJSON(r.Body, &input, 1024); err != nil {
		problem(w, 400, "Zadejte PIN playlistu.")
		return
	}
	if status, message := a.checkPIN(r, input.PIN, a.snapshot().Settings.PlayerPIN); status != 0 {
		problem(w, status, message)
		return
	}
	const duration = 30 * 24 * time.Hour
	now := time.Now()
	token := randomSecret()
	a.mu.Lock()
	if !secureEqual(input.PIN, a.state.Settings.PlayerPIN) {
		a.mu.Unlock()
		problem(w, 403, "PIN playlistu se změnil.")
		return
	}
	for key, session := range a.viewers {
		if !session.expires.After(now) || session.pin != input.PIN {
			delete(a.viewers, key)
		}
	}
	if prior, err := r.Cookie(viewerCookie); err == nil {
		delete(a.viewers, prior.Value)
	}
	a.viewers[token] = viewerSession{pin: input.PIN, expires: now.Add(duration)}
	a.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: viewerCookie, Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil, MaxAge: int(duration.Seconds())})
	w.WriteHeader(http.StatusNoContent)
}

func (a *app) viewerLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(viewerCookie); err == nil {
		a.mu.Lock()
		delete(a.viewers, cookie.Value)
		a.mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: viewerCookie, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil, MaxAge: -1})
	w.WriteHeader(http.StatusNoContent)
}

func (a *app) watchLineup(w http.ResponseWriter, _ *http.Request) {
	type summary struct {
		ID           string `json:"id"`
		Name         string `json:"name"`
		OriginalName string `json:"originalName"`
		Group        string `json:"group"`
		Logo         string `json:"logo"`
		Kind         string `json:"kind"`
		Number       int    `json:"number"`
		AudioOnly    bool   `json:"audioOnly,omitempty"`
		Quality      string `json:"quality,omitempty"`
		BackupCount  int    `json:"backupCount,omitempty"`
	}
	lineup := makeLineup(a.snapshot(), false)
	result := make([]summary, 0, len(lineup))
	for _, ch := range lineup {
		if ch.Kind != "" {
			result = append(result, summary{ch.ID, ch.Name, ch.OriginalName, ch.Group, ch.Logo, ch.Kind, ch.Number, ch.AudioOnly, ch.Edit.Quality, len(ch.Edit.backupIDs())})
		}
	}
	jsonResponse(w, 200, result)
}
