// Package qbittest provides a fake qBittorrent Web API server for integration
// tests, so the real qBittorrent client runs against an in-process stand-in.
//
// Typical usage:
//
//	qb := qbittest.New(t)
//	// point a downloader record's URL at qb.URL, run the code under test, then:
//	torrent, ok := qb.Torrent(hash)
//
// Logins are answered as qBittorrent does — 200 "Ok." with a session cookie,
// 200 "Fails." for rejected credentials, 403 for a banned address — per
// AnswerLogins, and every other endpoint answers 403 without a live session.
//
// The fake keeps torrents, categories and tags in memory. Adding a torrent
// records its category but never creates one: like a strict qBittorrent, a
// category exists only once createCategory has made it. A torrent is added
// either as a magnet (urls) or as an uploaded .torrent file (torrents), and is
// recorded by its info hash either way. Any endpoint the fake doesn't implement fails the test loudly with
// t.Errorf and HTTP 501, so a call the code under test shouldn't make (pause,
// delete) is caught rather than silently answered.
package qbittest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/kyleaupton/arrflix/internal/downloader"
)

// Torrent is the fake's record of one added torrent.
type Torrent struct {
	Hash     string
	Name     string
	Category string
	// SavePath is the savepath form value the add carried; empty when none.
	SavePath string
	Tags     []string
}

// Server is a fake qBittorrent Web API.
type Server struct {
	URL string

	t   *testing.T
	srv *httptest.Server

	mu         sync.Mutex
	torrents   map[string]*Torrent
	categories map[string]bool
	tagCalls   int
	failTags   bool
	onAdd      func(hash string)

	loginAnswer LoginAnswer
	logins      int
	credentials *[2]string
	cookieName  string
	sessions    map[string]bool
}

// LoginAnswer is how the fake answers a login.
type LoginAnswer int

const (
	// LoginOK accepts the login: 200 "Ok." and a session cookie.
	LoginOK LoginAnswer = iota
	// LoginRejected turns the credentials down: 200 "Fails.".
	LoginRejected
	// LoginBanned answers 403, as qBittorrent does once it has banned the
	// client's address.
	LoginBanned
)

// New starts a fake qBittorrent server, closed automatically when the test ends.
func New(t *testing.T) *Server {
	t.Helper()
	s := &Server{
		t:          t,
		torrents:   map[string]*Torrent{},
		categories: map[string]bool{},
		cookieName: "SID",
		sessions:   map[string]bool{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v2/auth/login", s.login)
	mux.HandleFunc("GET /api/v2/app/version", s.authed(text("v4.6.7")))
	mux.HandleFunc("GET /api/v2/app/webapiVersion", s.authed(text("2.9.3")))
	mux.HandleFunc("GET /api/v2/torrents/categories", s.authed(s.listCategories))
	mux.HandleFunc("POST /api/v2/torrents/createCategory", s.authed(s.createCategory))
	mux.HandleFunc("POST /api/v2/torrents/add", s.authed(s.add))
	mux.HandleFunc("POST /api/v2/torrents/addTags", s.authed(s.addTags))
	mux.HandleFunc("GET /api/v2/torrents/info", s.authed(s.info))
	mux.HandleFunc("GET /api/v2/torrents/files", s.authed(s.files))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("qbittest: unexpected request %s %s", r.Method, r.URL.Path)
		http.Error(w, "not implemented by qbittest", http.StatusNotImplemented)
	})
	s.srv = httptest.NewServer(mux)
	s.URL = s.srv.URL
	t.Cleanup(s.srv.Close)
	return s
}

// Close shuts the server down, making the downloader unreachable.
func (s *Server) Close() { s.srv.Close() }

// AnswerLogins sets how every later login is answered.
func (s *Server) AnswerLogins(a LoginAnswer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loginAnswer = a
}

// RequireCredentials makes every later login with any other username or
// password answer as LoginRejected does.
func (s *Server) RequireCredentials(username, password string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.credentials = &[2]string{username, password}
}

// Logins counts login requests, however they were answered.
func (s *Server) Logins() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.logins
}

// SessionCookie sets the name of the cookie later logins set and requests must
// carry: "SID" by default, "QBT_SID_<port>" on newer qBittorrent versions.
func (s *Server) SessionCookie(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cookieName = name
}

// ExpireSessions ends every session, so the next request needs a new login.
func (s *Server) ExpireSessions() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions = map[string]bool{}
}

// SeedCategory creates a category up front, as if the user had made it.
func (s *Server) SeedCategory(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.categories[name] = true
}

// OnAdd registers a hook run while an add request is in flight, after the
// torrent is recorded and before the response is sent. A hook that blocks holds
// the caller's add open.
func (s *Server) OnAdd(fn func(hash string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onAdd = fn
}

// FailTags makes every addTags call answer HTTP 500 (still counted).
func (s *Server) FailTags() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failTags = true
}

// Torrent returns a copy of the torrent with the given hash.
func (s *Server) Torrent(hash string) (Torrent, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tor, ok := s.torrents[hash]
	if !ok {
		return Torrent{}, false
	}
	out := *tor
	out.Tags = slices.Clone(tor.Tags)
	return out, true
}

// HasCategory reports whether the category exists.
func (s *Server) HasCategory(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.categories[name]
}

// TagCalls counts addTags requests, failed ones included.
func (s *Server) TagCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tagCalls
}

func text(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.logins++
	answer := s.loginAnswer
	if answer == LoginOK && s.credentials != nil &&
		(r.FormValue("username") != s.credentials[0] || r.FormValue("password") != s.credentials[1]) {
		answer = LoginRejected
	}
	switch answer {
	case LoginRejected:
		_, _ = w.Write([]byte("Fails."))
	case LoginBanned:
		http.Error(w, "Your IP address has been banned after too many failed authentication attempts.", http.StatusForbidden)
	default:
		value := fmt.Sprintf("qbittest-session-%d", s.logins)
		s.sessions[value] = true
		http.SetCookie(w, &http.Cookie{Name: s.cookieName, Value: value})
		_, _ = w.Write([]byte("Ok."))
	}
}

// authed answers 403, as qBittorrent does, unless the request carries a live
// session cookie under the current cookie name.
func (s *Server) authed(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		cookie, err := r.Cookie(s.cookieName)
		live := err == nil && s.sessions[cookie.Value]
		s.mu.Unlock()
		if !live {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

func (s *Server) listCategories(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	out := map[string]any{}
	for name := range s.categories {
		out[name] = map[string]string{"name": name, "savePath": ""}
	}
	s.mu.Unlock()
	writeJSON(w, out)
}

func (s *Server) createCategory(w http.ResponseWriter, r *http.Request) {
	name := r.FormValue("category")
	s.mu.Lock()
	defer s.mu.Unlock()
	if name == "" || s.categories[name] {
		http.Error(w, "", http.StatusConflict)
		return
	}
	s.categories[name] = true
}

func (s *Server) add(w http.ResponseWriter, r *http.Request) {
	var hash, name string
	if file, header, err := r.FormFile("torrents"); err == nil {
		data, err := io.ReadAll(file)
		_ = file.Close()
		if err != nil {
			s.t.Errorf("qbittest: read uploaded torrent: %v", err)
			http.Error(w, "unreadable upload", http.StatusBadRequest)
			return
		}
		hash, err = downloader.TorrentInfoHash(data)
		if err != nil {
			s.t.Errorf("qbittest: uploaded torrent %q has no info hash: %v", header.Filename, err)
			http.Error(w, "malformed torrent", http.StatusBadRequest)
			return
		}
		name = strings.TrimSuffix(header.Filename, ".torrent")
	} else {
		magnet := r.FormValue("urls")
		u, err := url.Parse(magnet)
		if err != nil || u.Scheme != "magnet" {
			s.t.Errorf("qbittest: add supports magnet links and .torrent uploads only, got urls=%q", magnet)
			http.Error(w, "magnet or torrent upload only", http.StatusNotImplemented)
			return
		}
		for _, xt := range u.Query()["xt"] {
			if h, ok := strings.CutPrefix(xt, "urn:btih:"); ok {
				hash = strings.ToLower(h)
			}
		}
		name = u.Query().Get("dn")
	}
	tor := &Torrent{Hash: hash, Name: name, Category: r.FormValue("category"), SavePath: r.FormValue("savepath")}
	if tags := r.FormValue("tags"); tags != "" {
		tor.Tags = strings.Split(tags, ",")
	}

	s.mu.Lock()
	s.torrents[hash] = tor
	hook := s.onAdd
	s.mu.Unlock()

	if hook != nil {
		hook(hash)
	}
	_, _ = w.Write([]byte("Ok."))
}

func (s *Server) addTags(w http.ResponseWriter, r *http.Request) {
	hashes := strings.Split(r.FormValue("hashes"), "|")
	tags := strings.Split(r.FormValue("tags"), ",")

	s.mu.Lock()
	defer s.mu.Unlock()
	s.tagCalls++
	if s.failTags {
		http.Error(w, "qbittest: tagging fails", http.StatusInternalServerError)
		return
	}
	for _, h := range hashes {
		tor, ok := s.torrents[h]
		if !ok {
			continue
		}
		for _, tag := range tags {
			if !slices.Contains(tor.Tags, tag) {
				tor.Tags = append(tor.Tags, tag)
			}
		}
	}
}

func (s *Server) info(w http.ResponseWriter, r *http.Request) {
	var filter []string
	if h := r.URL.Query().Get("hashes"); h != "" {
		filter = strings.Split(h, "|")
	}
	s.mu.Lock()
	out := []map[string]any{}
	for hash, tor := range s.torrents {
		if filter != nil && !slices.Contains(filter, hash) {
			continue
		}
		out = append(out, map[string]any{
			"hash":     hash,
			"name":     tor.Name,
			"state":    "downloading",
			"progress": 0.5,
			"category": tor.Category,
			"tags":     strings.Join(tor.Tags, ","),
		})
	}
	s.mu.Unlock()
	writeJSON(w, out)
}

func (s *Server) files(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, []any{})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
