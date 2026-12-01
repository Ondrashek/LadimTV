package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Recovery codes have 256 bits of random entropy; only their digest is stored.
func recoveryDigest(code string) string {
	sum := sha256.Sum256([]byte(code))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func saveCredentials(dir string, c credentials) error {
	return atomicWrite(filepath.Join(dir, "auth.json"), func(w io.Writer) error { return json.NewEncoder(w).Encode(c) })
}

func generateOfflineRecovery(dir string) (string, error) {
	var c credentials
	if err := readJSON(filepath.Join(dir, "auth.json"), &c); err != nil {
		return "", err
	}
	if c.Hash == "" || c.Salt == "" {
		return "", errors.New("heslo zatím nebylo nastaveno")
	}
	code := randomSecret()
	c.RecoveryHash = recoveryDigest(code)
	if err := saveCredentials(dir, c); err != nil {
		return "", err
	}
	return code, nil
}

// Share the login throttle so password verification cannot bypass it.
// Call while holding a.mu.
func (a *app) allowAuthAttempt(now time.Time) bool {
	a.loginTimes = slices.DeleteFunc(a.loginTimes, func(t time.Time) bool { return now.Sub(t) > time.Minute })
	if len(a.loginTimes) >= 10 {
		return false
	}
	a.loginTimes = append(a.loginTimes, now)
	return true
}

func (a *app) accountAction(w http.ResponseWriter, r *http.Request, action string) {
	if !mutation(r) {
		problem(w, 403, "neplatný požadavek")
		return
	}
	var req struct {
		Current  string `json:"current"`
		Password string `json:"password"`
		Confirm  string `json:"confirm"`
		Code     string `json:"code"`
	}
	if err := decodeJSON(r.Body, &req, 16<<10); err != nil || len(req.Current) > 1024 || len(req.Password) > 1024 || len(req.Confirm) > 1024 || len(req.Code) > 128 {
		problem(w, 400, "neplatný požadavek")
		return
	}
	if action != "generate" {
		if len([]rune(req.Password)) < 10 {
			problem(w, 400, "heslo musí mít alespoň 10 znaků")
			return
		}
		if req.Password != req.Confirm {
			problem(w, 400, "hesla se neshodují")
			return
		}
	}
	a.mu.Lock()
	if !a.allowAuthAttempt(time.Now()) {
		a.mu.Unlock()
		problem(w, 429, "příliš mnoho pokusů, zkuste to za minutu")
		return
	}
	stored := a.auth
	a.mu.Unlock()
	if action == "recover" {
		if stored.Hash == "" || stored.RecoveryHash == "" || !secureEqual(recoveryDigest(strings.TrimSpace(req.Code)), stored.RecoveryHash) {
			problem(w, 400, "neplatný nebo již použitý obnovovací kód")
			return
		}
	} else if stored.Hash == "" || req.Current == "" || !secureEqual(passwordHash(req.Current, stored.Salt), stored.Hash) {
		problem(w, 400, "nesprávné aktuální heslo")
		return
	}
	next := stored
	code := ""
	if action == "generate" {
		code = randomSecret()
		next.RecoveryHash = recoveryDigest(code)
	} else {
		next.Salt = randomSecret()
		next.Hash = passwordHash(req.Password, next.Salt)
		// Invalidate any previous recovery code after a password change or reset.
		next.RecoveryHash = ""
	}
	a.mu.Lock()
	// Prevent an in-flight login/recovery/rotation from using superseded credentials.
	if a.auth != stored {
		a.mu.Unlock()
		problem(w, 409, "přihlašovací údaje se změnily, zkuste to znovu")
		return
	}
	if action != "recover" {
		cookie, err := r.Cookie("ladimtv")
		if err != nil || !a.sessions[cookie.Value].After(time.Now()) {
			a.mu.Unlock()
			problem(w, 401, "přihlaste se do správy")
			return
		}
	}
	if err := saveCredentials(a.dir, next); err != nil {
		a.mu.Unlock()
		internal(w, err)
		return
	}
	a.auth = next
	if action != "generate" {
		clear(a.sessions)
	}
	a.mu.Unlock()
	if action == "generate" {
		jsonResponse(w, 200, map[string]string{"code": code})
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "ladimtv", Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil, MaxAge: -1})
	w.WriteHeader(http.StatusNoContent)
}

func printOfflineRecovery(dir string) error {
	code, err := generateOfflineRecovery(dir)
	if err != nil {
		return err
	}
	fmt.Println(code)
	return nil
}
