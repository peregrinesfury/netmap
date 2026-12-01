package main

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// Auth is a single password for the whole app, chosen the first time the page opens.
// Only its bcrypt hash is stored (auth.json in the data folder). Delete that file,
// or run `netmap -reset-password`, to choose a new one.
type Auth struct {
	mu       sync.Mutex
	path     string
	hash     []byte
	sessions map[string]time.Time
}

const sessionCookie = "netmap_session"
const sessionLife = 30 * 24 * time.Hour

func OpenAuth(dir string) (*Auth, error) {
	a := &Auth{path: filepath.Join(dir, "auth.json"), sessions: map[string]time.Time{}}
	raw, err := os.ReadFile(a.path)
	if errors.Is(err, os.ErrNotExist) {
		return a, nil
	} else if err != nil {
		return nil, err
	}
	var f struct {
		Hash string `json:"hash"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, err
	}
	a.hash = []byte(f.Hash)
	return a, nil
}

func (a *Auth) NeedsSetup() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.hash) == 0
}

func (a *Auth) SetPassword(pw string) error {
	if len(pw) < 8 {
		return errors.New("use at least 8 characters")
	}
	h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	b, _ := json.Marshal(map[string]string{"hash": string(h)})
	if err := os.WriteFile(a.path, b, 0o600); err != nil {
		return err
	}
	a.mu.Lock()
	a.hash = h
	a.sessions = map[string]time.Time{} // sign everyone else out
	a.mu.Unlock()
	return nil
}

func (a *Auth) Check(pw string) bool {
	a.mu.Lock()
	h := a.hash
	a.mu.Unlock()
	return len(h) > 0 && bcrypt.CompareHashAndPassword(h, []byte(pw)) == nil
}

func (a *Auth) NewSession(w http.ResponseWriter, r *http.Request) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	tok := base64.RawURLEncoding.EncodeToString(b)
	a.mu.Lock()
	a.sessions[tok] = time.Now().Add(sessionLife)
	a.mu.Unlock()
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: tok, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil,
		Expires: time.Now().Add(sessionLife),
	})
}

func (a *Auth) EndSession(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		a.mu.Lock()
		delete(a.sessions, c.Value)
		a.mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1})
}

func (a *Auth) Valid(r *http.Request) bool {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for tok, exp := range a.sessions {
		if subtle.ConstantTimeCompare([]byte(tok), []byte(c.Value)) == 1 {
			if time.Now().After(exp) {
				delete(a.sessions, tok)
				return false
			}
			return true
		}
	}
	return false
}
