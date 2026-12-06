package main

import (
	"crypto/subtle"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

//go:embed web/*
var assets embed.FS

type credentials struct {
	Salt         string `json:"salt"`
	Hash         string `json:"hash"`
	RecoveryHash string `json:"recoveryHash,omitempty"`
}

func passwordHash(password, salt string) string {
	key := derivePasswordKey(password, []byte(salt))
	return base64.RawURLEncoding.EncodeToString(key)
}

func (a *app) authorized(r *http.Request) bool {
	cookie, err := r.Cookie("ladimtv")
	if err != nil {
		return false
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.sessions[cookie.Value].After(time.Now())
}

func jsonResponse(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(data)
}

func problem(w http.ResponseWriter, status int, message string) {
	jsonResponse(w, status, map[string]string{"error": message})
}

func internal(w http.ResponseWriter, err error) {
	log.Printf("operace LadímTV: %v", err)
	problem(w, http.StatusInternalServerError, "operaci se nepodařilo uložit nebo dokončit")
}

func mutation(r *http.Request) bool {
	return r.Header.Get("X-LadimTV") == "1" && r.Header.Get("Sec-Fetch-Site") != "cross-site"
}

func (a *app) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/session", func(w http.ResponseWriter, r *http.Request) {
		a.mu.RLock()
		setup := a.auth.Hash == ""
		a.mu.RUnlock()
		jsonResponse(w, 200, map[string]bool{"setup": setup, "authenticated": a.authorized(r)})
	})
	mux.HandleFunc("POST /api/login", a.login)
	mux.HandleFunc("POST /api/logout", a.admin(a.logout))
	mux.HandleFunc("POST /api/password", a.admin(func(w http.ResponseWriter, r *http.Request) { a.accountAction(w, r, "change") }))
	mux.HandleFunc("POST /api/recovery-code", a.admin(func(w http.ResponseWriter, r *http.Request) { a.accountAction(w, r, "generate") }))
	mux.HandleFunc("POST /api/recover-password", func(w http.ResponseWriter, r *http.Request) { a.accountAction(w, r, "recover") })
	mux.HandleFunc("GET /api/state", a.admin(a.getState))
	mux.HandleFunc("GET /api/ffmpeg-devices", a.admin(a.getFFmpegDevices))
	mux.HandleFunc("POST /api/ffmpeg-test", a.admin(a.testFFmpegDevice))
	mux.HandleFunc("GET /api/channels", a.admin(a.getChannels))
	mux.HandleFunc("PATCH /api/channels", a.admin(a.patchLineup))
	mux.HandleFunc("POST /api/channels/renumber", a.admin(a.renumberLineup))
	mux.HandleFunc("POST /api/channels/stream-urls", a.admin(a.replaceLineupURLs))
	mux.HandleFunc("PUT /api/channels/{id}", a.admin(a.putChannel))
	mux.HandleFunc("PUT /api/channels/{id}/number", a.admin(a.putNumber))
	mux.HandleFunc("PUT /api/order", a.admin(a.putOrder))
	mux.HandleFunc("GET /api/epg-options", a.admin(a.guideOptions))
	mux.HandleFunc("GET /api/programmes/{id}", a.viewOnly(a.programmes))
	mux.HandleFunc("GET /api/programmes", a.viewOnly(a.programmeGrid))
	mux.HandleFunc("POST /api/playback/{web}/stop", a.viewOnly(a.stopPlayback))
	mux.HandleFunc("POST /api/playback/{web}/error", a.viewOnly(a.reportPlaybackError))
	mux.HandleFunc("GET /api/playback-log", a.admin(a.getPlaybackLog))
	mux.HandleFunc("DELETE /api/playback-log", a.admin(a.clearPlaybackLog))
	mux.HandleFunc("GET /api/epg-log", a.admin(a.getEPGLog))
	mux.HandleFunc("DELETE /api/epg-log", a.admin(a.clearEPGLog))
	mux.HandleFunc("GET /api/watch/session", a.watchSession)
	mux.HandleFunc("POST /api/watch/login", a.viewerLogin)
	mux.HandleFunc("POST /api/watch/logout", a.viewOnly(a.viewerLogout))
	mux.HandleFunc("GET /api/watch/channels", a.viewOnly(a.watchLineup))
	mux.HandleFunc("GET /api/guide", a.guideSchedule)
	mux.HandleFunc("POST /api/guide/login", a.viewerLogin)
	mux.HandleFunc("POST /api/guide/logout", a.viewOnly(a.viewerLogout))
	mux.HandleFunc("PUT /api/settings", a.admin(a.putSettings))
	mux.HandleFunc("POST /api/refresh", a.admin(a.refreshSources))
	mux.HandleFunc("POST /api/refresh/{source}", a.admin(a.refreshSources))
	mux.HandleFunc("GET /api/backup", a.admin(a.downloadBackup))
	mux.HandleFunc("GET /api/backups", a.admin(a.listBackups))
	mux.HandleFunc("POST /api/restore", a.admin(a.restoreBackup))
	mux.HandleFunc("GET /playlist.m3u8", a.exportPlaylist)
	mux.HandleFunc("GET /epg.xml", a.exportGuide)
	mux.HandleFunc("GET /p/{pin}", a.exportPlaylist)
	mux.HandleFunc("GET /e/{pin}", a.exportGuide)
	mux.HandleFunc("GET /stream/{id}", a.stream)
	mux.HandleFunc("GET /preview/{id}", a.previewStream)
	mux.HandleFunc("GET /media/{session}/{asset}", a.streamAsset)
	web, _ := fs.Sub(assets, "web")
	mux.HandleFunc("GET /watch", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, web, "index.html")
	})
	mux.HandleFunc("GET /guide", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, web, "guide.html")
	})
	mux.Handle("GET /", http.FileServerFS(web))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' http: https:; media-src 'self' blob:; worker-src 'self' blob:; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
		mux.ServeHTTP(w, r)
	})
}

func (a *app) admin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !a.authorized(r) {
			problem(w, http.StatusUnauthorized, "přihlaste se do správy")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !mutation(r) {
			problem(w, http.StatusForbidden, "neplatný požadavek")
			return
		}
		next(w, r)
	}
}

func (a *app) login(w http.ResponseWriter, r *http.Request) {
	if !mutation(r) {
		problem(w, http.StatusForbidden, "neplatný požadavek")
		return
	}
	var request struct {
		Password string `json:"password"`
		Setup    bool   `json:"setup"`
	}
	if err := decodeJSON(r.Body, &request, 4096); err != nil || len(request.Password) > 1024 || request.Password == "" {
		problem(w, 400, "zadejte heslo")
		return
	}
	a.mu.Lock()
	now := time.Now()
	if !a.allowAuthAttempt(now) {
		a.mu.Unlock()
		problem(w, 429, "příliš mnoho pokusů, zkuste to za minutu")
		return
	}
	stored := a.auth
	a.mu.Unlock()
	if request.Setup && stored.Hash == "" {
		if len([]rune(request.Password)) < 10 {
			problem(w, 400, "heslo musí mít alespoň 10 znaků")
			return
		}
		stored.Salt = randomSecret()
		stored.Hash = passwordHash(request.Password, stored.Salt)
		a.mu.Lock()
		if a.auth.Hash != "" {
			a.mu.Unlock()
			problem(w, 409, "heslo už bylo nastaveno, obnovte stránku")
			return
		}
		err := saveCredentials(a.dir, stored)
		if err != nil {
			a.mu.Unlock()
			internal(w, err)
			return
		}
		a.auth = stored
		a.mu.Unlock()
	} else if stored.Hash == "" || !secureEqual(passwordHash(request.Password, stored.Salt), stored.Hash) {
		problem(w, 401, "nesprávné heslo")
		return
	}
	const duration = 12 * time.Hour
	key := randomSecret()
	a.mu.Lock()
	if a.auth != stored {
		a.mu.Unlock()
		problem(w, 409, "přihlašovací údaje se změnily, zkuste to znovu")
		return
	}
	for id, expiry := range a.sessions {
		if expiry.Before(now) {
			delete(a.sessions, id)
		}
	}
	a.sessions[key] = now.Add(duration)
	a.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: "ladimtv", Value: key, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil, MaxAge: int(duration.Seconds())})
	jsonResponse(w, 200, map[string]bool{"ok": true})
}

func (a *app) logout(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie("ladimtv")
	if err == nil {
		a.mu.Lock()
		delete(a.sessions, cookie.Value)
		a.mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: "ladimtv", Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil, MaxAge: -1})
	w.WriteHeader(http.StatusNoContent)
}

func secureEqual(left, right string) bool {
	return subtle.ConstantTimeCompare([]byte(left), []byte(right)) == 1
}

func (a *app) getState(w http.ResponseWriter, _ *http.Request) {
	running := a.seznamRunning.Load()
	s := a.snapshot()
	guides := make([]sourceStatus, 0, len(s.Settings.Guides))
	guideIDs := make([]string, 0, len(s.Settings.Guides))
	for _, source := range s.Settings.Guides {
		id := sourceID(source)
		guideIDs = append(guideIDs, id)
		guides = append(guides, s.Guides[id].sourceStatus)
	}
	jsonResponse(w, 200, map[string]any{"settings": s.Settings, "playlist": s.Playlist, "guides": guides, "guideIds": guideIDs, "seznamStatus": a.seznamStatus(s), "lastSeznamAttempt": s.LastSeznamAttempt, "refreshSchedules": refreshSchedules(s, time.Now()), "nasTimezone": time.Now().Location().String(), "seznamRunning": running, "seznamProgress": a.seznamProgress.Load(), "playerToken": s.PlayerToken, "transcoding": a.play.ffmpeg != "", "build": buildInfo()})
}

func (a *app) getChannels(w http.ResponseWriter, _ *http.Request) {
	jsonResponse(w, 200, makeLineup(a.snapshot(), true))
}

func (a *app) putChannel(w http.ResponseWriter, r *http.Request) {
	var edit channelEdit
	if err := decodeJSON(r.Body, &edit, 32<<10); err != nil {
		problem(w, 400, "neplatné údaje kanálu")
		return
	}
	if err := validateEdit(&edit); err != nil {
		problem(w, 400, err.Error())
		return
	}
	channelMutation(w, a.applyEdit(r.PathValue("id"), edit))
}

func (a *app) putNumber(w http.ResponseWriter, r *http.Request) {
	var request struct{ Number int }
	if err := decodeJSON(r.Body, &request, 4096); err != nil || request.Number < 0 || request.Number > 999999 {
		problem(w, 400, "číslo kanálu musí být od 1 do 999 999")
		return
	}
	channelMutation(w, a.setChannelNumber(r.PathValue("id"), request.Number))
}

func (a *app) putOrder(w http.ResponseWriter, r *http.Request) {
	var request struct {
		ID, Target string
		After      bool
	}
	if err := decodeJSON(r.Body, &request, 4096); err != nil || !channelID.MatchString(request.ID) || !channelID.MatchString(request.Target) {
		problem(w, 400, "neplatný výběr kanálu")
		return
	}
	channelMutation(w, a.moveChannel(request.ID, request.Target, request.After))
}

func (a *app) renumberLineup(w http.ResponseWriter, r *http.Request) {
	var request struct{ Start int }
	if err := decodeJSON(r.Body, &request, 4096); err != nil || request.Start < 1 || request.Start > 999999 {
		problem(w, 400, "počáteční číslo musí být od 1 do 999 999")
		return
	}
	count, err := a.renumberChannels(request.Start)
	if err != nil {
		channelMutation(w, err)
		return
	}
	jsonResponse(w, 200, map[string]int{"count": count})
}

func (a *app) replaceLineupURLs(w http.ResponseWriter, r *http.Request) {
	var request struct{ From, To string }
	if err := decodeJSON(r.Body, &request, 32<<10); err != nil {
		problem(w, 400, "neplatné údaje pro přepis adres")
		return
	}
	count, err := a.replaceStreamURLs(request.From, request.To)
	if err != nil {
		channelMutation(w, err)
		return
	}
	jsonResponse(w, 200, map[string]int{"count": count})
}

func channelMutation(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errChannelMissing):
		problem(w, 404, err.Error())
	case errors.Is(err, errSelfBackup), errors.Is(err, errInvalidBackup), errors.Is(err, errNumberRange), errors.Is(err, errInvalidStreamURL), errors.Is(err, errStreamRewrite):
		problem(w, 400, err.Error())
	case err != nil:
		internal(w, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (a *app) guideOptions(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	query, include := normalizedName(q.Get("q")), q.Get("include")
	sourceFilter := q.Get("source")
	result := make([]guideMatch, 0, 80)
	index := indexGuides(a.snapshot())
	for key, item := range index.keys {
		isSeznam := strings.HasPrefix(key, seznamSourceID+":")
		if (sourceFilter == "seznam" && !isSeznam) || (sourceFilter == "external" && isSeznam) {
			continue
		}
		if len(query) != 0 && key != include && !strings.Contains(normalizedName(item.ID), query) && !strings.Contains(normalizedName(item.Name), query) && !strings.Contains(normalizedName(item.Source), query) && !slices.ContainsFunc(item.Aliases, func(name string) bool { return strings.Contains(normalizedName(name), query) }) {
			continue
		}
		result = append(result, item)
	}
	slices.SortFunc(result, func(a, b guideMatch) int {
		if (a.Key == include) != (b.Key == include) {
			if a.Key == include {
				return -1
			}
			return 1
		}
		if order := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); order != 0 {
			return order
		}
		return strings.Compare(a.Key, b.Key)
	})
	if sourceFilter == "seznam" {
		// Bounded by the catalog limit; let users browse every station, even without a search.
		jsonResponse(w, 200, result)
		return
	}
	jsonResponse(w, 200, result[:min(len(result), 80)])
}

func (a *app) putSettings(w http.ResponseWriter, r *http.Request) {
	var s settings
	if err := decodeJSON(r.Body, &s, 128<<10); err != nil {
		problem(w, 400, "neplatné nastavení zdrojů")
		return
	}
	if err := validateSettings(&s); err != nil {
		problem(w, 400, err.Error())
		return
	}
	if err := a.applySettings(s); err != nil {
		internal(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *app) refreshSources(w http.ResponseWriter, r *http.Request) {
	source := r.PathValue("source")
	if source == seznamSourceID || (source == "" && a.snapshot().Settings.Seznam.Enabled) {
		if err := a.startSeznamRefresh(source); errors.Is(err, errRefreshRunning) {
			problem(w, 409, err.Error())
		} else if errors.Is(err, errSourceMissing) {
			problem(w, 404, err.Error())
		} else if err != nil {
			internal(w, err)
		} else {
			a.getState(w, r)
		}
		return
	}
	if err := a.refreshSource(r.PathValue("source")); errors.Is(err, errRefreshRunning) || errors.Is(err, errSourcesChanged) {
		problem(w, 409, err.Error())
	} else if errors.Is(err, errSourceMissing) {
		problem(w, 404, err.Error())
	} else if err != nil {
		internal(w, err)
	} else {
		a.getState(w, r)
	}
}

func (a *app) listBackups(w http.ResponseWriter, _ *http.Request) {
	items, err := a.backups()
	if err != nil {
		internal(w, err)
		return
	}
	jsonResponse(w, 200, items)
}

func (a *app) downloadBackup(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name != "" {
		if !backupName.MatchString(name) {
			http.NotFound(w, r)
			return
		}
		file, err := os.Open(filepath.Join(a.dir, "backups", name))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer file.Close()
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
		io.Copy(w, file)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="LadimTV-`+time.Now().UTC().Format("20060102T150405Z")+`.zip"`)
	if err := writeBackup(w, a.snapshot()); err != nil {
		log.Printf("stažení zálohy: %v", err)
	}
}

func (a *app) restoreBackup(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxState))
	if err != nil {
		problem(w, 400, "zálohu se nepodařilo přečíst nebo je příliš velká")
		return
	}
	s, err := readBackup(data)
	if err != nil {
		problem(w, 400, err.Error())
		return
	}
	if err := a.restore(s); errors.Is(err, errRefreshRunning) {
		problem(w, 409, err.Error())
	} else if err != nil {
		internal(w, err)
	} else {
		w.WriteHeader(http.StatusNoContent)
	}
}

type pinFailure struct {
	count int
	until time.Time
}

func (a *app) allowPlayer(w http.ResponseWriter, r *http.Request, s state) bool {
	w.Header().Set("Content-Security-Policy", "sandbox")
	q := r.URL.Query()
	if s.PlayerToken != "" && secureEqual(q.Get("key"), s.PlayerToken) {
		return true
	}
	pin := firstValue(r.PathValue("pin"), q.Get("pin"))
	status, message := a.checkPIN(r, pin, s.Settings.PlayerPIN)
	if status != 0 {
		http.Error(w, message, status)
	}
	return status == 0
}

func (a *app) checkPIN(r *http.Request, pin, expected string) (int, string) {
	if !pinFormat.MatchString(pin) {
		return http.StatusForbidden, "Neplatný PIN přehrávače"
	}
	a.pinMu.Lock()
	defer a.pinMu.Unlock()
	now, ip := time.Now(), clientIP(r)
	if len(a.pinFailures) > 1024 {
		for key, failure := range a.pinFailures {
			if !failure.until.After(now) {
				delete(a.pinFailures, key)
			}
		}
	}
	failure := a.pinFailures[ip]
	if !failure.until.After(now) {
		failure = pinFailure{until: now.Add(time.Minute)}
	}
	if failure.count >= 20 {
		return http.StatusTooManyRequests, "Příliš mnoho pokusů o zadání PINu"
	}
	if !secureEqual(pin, expected) {
		failure.count++
		a.pinFailures[ip] = failure
		return http.StatusForbidden, "Neplatný PIN přehrávače"
	}
	return 0, ""
}

func (a *app) exportPlaylist(w http.ResponseWriter, r *http.Request) {
	s := a.snapshot()
	if !a.allowPlayer(w, r, s) {
		return
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	guide := url.URL{Scheme: scheme, Host: r.Host, Path: "/e/" + s.Settings.PlayerPIN}
	w.Header().Set("Content-Type", "application/x-mpegURL; charset=utf-8")
	if r.Method != http.MethodHead {
		if s.Settings.DirectPlayback {
			a.play.record(playbackInfo{Client: "Externí přehrávač", Mode: modeDirect}, "info", "Vydán playlist s adresami přímo u poskytovatele.")
		}
		writePlaylist(w, makeLineup(s, false), guide.String(), func(ch channel) string {
			if s.Settings.DirectPlayback || streamKind(ch.URL) == "" {
				return ch.URL
			}
			ext := ""
			if s.Edits[ch.ID].quality(s.Settings.StreamHeight) != 0 && a.play.ffmpeg != "" {
				ext = ".ts"
			} else if u, err := httpURL(ch.URL); err == nil && hlsExtension.MatchString(path.Ext(u.Path)) {
				ext = path.Ext(u.Path)
			}
			stream := url.URL{Scheme: scheme, Host: r.Host, Path: "/stream/" + ch.ID + ext, RawQuery: url.Values{"pin": {s.Settings.PlayerPIN}}.Encode()}
			return stream.String()
		})
	}
}

func (a *app) exportGuide(w http.ResponseWriter, r *http.Request) {
	a.mu.RLock()
	s := a.state
	if !a.allowPlayer(w, r, s) {
		a.mu.RUnlock()
		return
	}
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	if r.Method == http.MethodHead {
		a.mu.RUnlock()
		return
	}
	channels := makeLineup(s, false)
	files := a.guideFiles(s, channels)
	a.mu.RUnlock()
	defer func() {
		for _, file := range files {
			file.File.Close()
		}
	}()
	if err := writeGuide(w, channels, files); err != nil && r.Context().Err() == nil {
		log.Printf("výstup EPG: %v", err)
	}
}
