// Package api serves the browser UI and its REST/SSE API on 127.0.0.1.
//
// Security model: the server only listens on loopback, checks the Host header
// (DNS-rebinding protection), requires a per-install token (exchanged for an
// HttpOnly SameSite=Strict cookie) and requires a custom header on mutating
// requests (CSRF protection). Received files are served sandboxed.
package api

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Jeffiston/V-Chat/internal/core"
	"github.com/Jeffiston/V-Chat/internal/icon"
)

// Server is the local UI server.
type Server struct {
	svc    *core.Service
	token  string
	port   int
	static fs.FS
	tray   bool
	logf   func(string, ...any)

	favicon, faviconUnread, logo []byte
	show                         func(conv string)
}

// Options configures the UI server.
type Options struct {
	Service *core.Service
	Token   string
	Port    int
	Static  fs.FS // web assets (index.html, app.js, style.css)
	Tray    bool  // whether a tray icon handles notifications
	// Show brings the chat window to the front (opening one if needed);
	// called when V-Chat is started a second time.
	Show func(conv string)
	Logf func(string, ...any)
}

// New creates the UI server.
func New(o Options) *Server {
	if o.Logf == nil {
		o.Logf = func(string, ...any) {}
	}
	if o.Show == nil {
		o.Show = func(string) {}
	}
	return &Server{svc: o.Service, token: o.Token, port: o.Port, static: o.Static, tray: o.Tray, logf: o.Logf, show: o.Show,
		favicon: icon.PNG(32, false), faviconUnread: icon.PNG(32, true), logo: icon.PNG(128, false)}
}

func (s *Server) cookieName() string { return "vchat_" + strconv.Itoa(s.port) }

// Handler returns the HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/ping", s.ping)
	mux.HandleFunc("GET /auth", s.auth)
	mux.HandleFunc("GET /favicon.png", s.png(func() []byte { return s.favicon }))
	mux.HandleFunc("GET /favicon-unread.png", s.png(func() []byte { return s.faviconUnread }))
	mux.HandleFunc("GET /logo.png", s.png(func() []byte { return s.logo }))

	api := http.NewServeMux()
	api.HandleFunc("GET /api/me", s.getMe)
	api.HandleFunc("PUT /api/me", s.putMe)
	api.HandleFunc("GET /api/peers", s.getPeers)
	api.HandleFunc("GET /api/conversations", s.getConvs)
	api.HandleFunc("GET /api/conversations/{conv}", s.getConv)
	api.HandleFunc("GET /api/conversations/{conv}/messages", s.getMessages)
	api.HandleFunc("POST /api/conversations/{conv}/messages", s.postMessage)
	api.HandleFunc("POST /api/conversations/{conv}/read", s.postRead)
	api.HandleFunc("POST /api/conversations/{conv}/typing", s.postTyping)
	api.HandleFunc("PUT /api/conversations/{conv}/pin", s.putPin)
	api.HandleFunc("DELETE /api/conversations/{conv}", s.deleteConv)
	api.HandleFunc("POST /api/sounds/{name}/play", s.playSound)
	api.HandleFunc("PATCH /api/messages/{id}", s.patchMessage)
	api.HandleFunc("DELETE /api/messages/{id}", s.deleteMessage)
	api.HandleFunc("POST /api/messages/{id}/react", s.postReact)
	api.HandleFunc("POST /api/messages/{id}/forward", s.postForward)
	api.HandleFunc("GET /api/messages/{id}/info", s.getMessageInfo)
	api.HandleFunc("POST /api/groups", s.postGroup)
	api.HandleFunc("PATCH /api/groups/{id}", s.patchGroup)
	api.HandleFunc("POST /api/groups/{id}/leave", s.leaveGroup)
	api.HandleFunc("POST /api/ui-state", s.postUIState)
	api.HandleFunc("POST /api/show", s.postShow)
	api.HandleFunc("GET /api/files/{hash}", s.getFile)
	api.HandleFunc("GET /api/events", s.events)
	mux.Handle("/api/", s.requireAuth(api))

	static := http.FileServer(http.FS(s.static))
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' blob: data:; media-src 'self' blob:; style-src 'self'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-cache")
		static.ServeHTTP(w, r)
	}))
	return s.checkHost(mux)
}

// checkHost rejects requests whose Host is not this loopback server
// (protects against DNS rebinding).
func (s *Server) checkHost(next http.Handler) http.Handler {
	ok := map[string]bool{
		"127.0.0.1:" + strconv.Itoa(s.port): true,
		"localhost:" + strconv.Itoa(s.port): true,
		"[::1]:" + strconv.Itoa(s.port):     true,
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !ok[strings.ToLower(r.Host)] {
			http.Error(w, "invalid host", http.StatusMisdirectedRequest)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) authorized(r *http.Request) bool {
	if c, err := r.Cookie(s.cookieName()); err == nil && subtle.ConstantTimeCompare([]byte(c.Value), []byte(s.token)) == 1 {
		return true
	}
	if h := r.Header.Get("X-Vchat-Token"); h != "" && subtle.ConstantTimeCompare([]byte(h), []byte(s.token)) == 1 {
		return true
	}
	return false
}

func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.authorized(r) {
			writeErr(w, http.StatusUnauthorized, "not authorized: open V-Chat from the tray icon")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get("X-Vchat") != "1" {
			writeErr(w, http.StatusForbidden, "missing X-VChat header")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

var convRE = regexp.MustCompile(`^(dm|g):[0-9a-f]{32}$`)

// auth exchanges the token for a cookie. An optional c=<conversation>
// opens that chat (used when a notification is clicked).
func (s *Server) auth(w http.ResponseWriter, r *http.Request) {
	if subtle.ConstantTimeCompare([]byte(r.URL.Query().Get("t")), []byte(s.token)) != 1 {
		http.Error(w, "invalid token", http.StatusUnauthorized)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: s.cookieName(), Value: s.token, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, MaxAge: 10 * 365 * 24 * 3600})
	target := "/"
	if c := r.URL.Query().Get("c"); convRE.MatchString(c) {
		target = "/#c=" + c
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func (s *Server) ping(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]string{"app": "vchat", "id": s.svc.SelfID(), "version": core.Version})
}

func (s *Server) png(data func() []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "max-age=86400")
		w.Write(data())
	}
}

// ---- handlers ----

type meResponse struct {
	core.Me
	Tray bool `json:"tray"`
}

func (s *Server) getMe(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, meResponse{Me: s.svc.Me(), Tray: s.tray})
}

func (s *Server) putMe(w http.ResponseWriter, r *http.Request) {
	var u core.SettingsUpdate
	if !readJSON(w, r, &u) {
		return
	}
	me, err := s.svc.UpdateSettings(u)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, meResponse{Me: me, Tray: s.tray})
}

func (s *Server) getPeers(w http.ResponseWriter, r *http.Request) {
	ps, err := s.svc.Peers()
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, nonNil(ps))
}

func (s *Server) getConvs(w http.ResponseWriter, r *http.Request) {
	cs, err := s.svc.Conversations()
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, nonNil(cs))
}

func (s *Server) getConv(w http.ResponseWriter, r *http.Request) {
	c, err := s.svc.Conversation(r.PathValue("conv"))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, c)
}

func (s *Server) getMessages(w http.ResponseWriter, r *http.Request) {
	before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	ms, err := s.svc.Messages(r.PathValue("conv"), before, limit)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, nonNil(ms))
}

func (s *Server) postMessage(w http.ResponseWriter, r *http.Request) {
	conv := r.PathValue("conv")
	ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if ct != "multipart/form-data" {
		var body struct {
			Text    string `json:"text"`
			ReplyTo string `json:"replyTo"`
		}
		if !readJSON(w, r, &body) {
			return
		}
		m, err := s.svc.SendText(conv, body.Text, body.ReplyTo)
		if err != nil {
			s.fail(w, err)
			return
		}
		writeJSON(w, m)
		return
	}
	// Multipart: optional "text" (caption) and "replyTo" fields followed by a "file" part.
	mr, err := r.MultipartReader()
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var caption, replyTo string
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		switch part.FormName() {
		case "text":
			b, _ := io.ReadAll(io.LimitReader(part, core.MaxTextLen+1))
			caption = string(b)
		case "replyTo":
			b, _ := io.ReadAll(io.LimitReader(part, 64))
			replyTo = string(b)
		case "file":
			m, err := s.svc.SendFile(conv, caption, replyTo, part.FileName(), part.Header.Get("Content-Type"), part)
			if err != nil {
				s.fail(w, err)
				return
			}
			writeJSON(w, m)
			return
		}
	}
	writeErr(w, http.StatusBadRequest, "missing file")
}

// postRead marks a chat as read up to the newest message the user has seen
// ({"upTo": <message ts>}; an empty body marks everything).
func (s *Server) postRead(w http.ResponseWriter, r *http.Request) {
	var body struct {
		UpTo int64 `json:"upTo"`
	}
	if r.ContentLength != 0 && !readJSON(w, r, &body) {
		return
	}
	if err := s.svc.MarkRead(r.PathValue("conv"), body.UpTo); err != nil {
		s.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) postTyping(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.SendTyping(r.PathValue("conv")); err != nil {
		s.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) putPin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Pinned bool `json:"pinned"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	if err := s.svc.SetPinned(r.PathValue("conv"), body.Pinned); err != nil {
		s.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteConv(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.DeleteConversation(r.PathValue("conv")); err != nil {
		s.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) playSound(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.PreviewSound(r.PathValue("name")); err != nil {
		s.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// postForward forwards a message to other chats: {"to": ["dm:<id>", "g:<id>"]}.
func (s *Server) postForward(w http.ResponseWriter, r *http.Request) {
	var body struct {
		To []string `json:"to"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	ms, err := s.svc.Forward(r.PathValue("id"), body.To)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, map[string]any{"messages": nonNil(ms)})
}

func (s *Server) patchMessage(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Text string `json:"text"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	m, err := s.svc.EditMessage(r.PathValue("id"), body.Text)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, m)
}

func (s *Server) deleteMessage(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.DeleteMessage(r.PathValue("id")); err != nil {
		s.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) postReact(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Emoji string `json:"emoji"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	m, err := s.svc.React(r.PathValue("id"), body.Emoji)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, m)
}

func (s *Server) getMessageInfo(w http.ResponseWriter, r *http.Request) {
	info, err := s.svc.MessageInfo(r.PathValue("id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, info)
}

func (s *Server) postGroup(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name    string   `json:"name"`
		Members []string `json:"members"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	g, err := s.svc.CreateGroup(body.Name, body.Members)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, g)
}

func (s *Server) patchGroup(w http.ResponseWriter, r *http.Request) {
	var u core.GroupUpdate
	if !readJSON(w, r, &u) {
		return
	}
	g, err := s.svc.UpdateGroup(r.PathValue("id"), u)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, g)
}

func (s *Server) leaveGroup(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.LeaveGroup(r.PathValue("id")); err != nil {
		s.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// postShow is called by a second V-Chat start: bring the window to the front.
func (s *Server) postShow(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Conv string `json:"conv"`
	}
	if r.ContentLength != 0 && !readJSON(w, r, &body) {
		return
	}
	if body.Conv != "" && !convRE.MatchString(body.Conv) {
		writeErr(w, http.StatusBadRequest, "invalid conversation")
		return
	}
	go s.show(body.Conv)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) postUIState(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Visible   bool   `json:"visible"`
		Conv      string `json:"conv"`
		WebNotify bool   `json:"webNotify"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	s.svc.SetUIState(body.Visible, body.Conv, body.WebNotify)
	w.WriteHeader(http.StatusNoContent)
}

// inlineTypes are shown in the browser; everything else is downloaded.
var inlineTypes = map[string]bool{
	"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true, "image/bmp": true, "image/avif": true,
	"video/mp4": true, "video/webm": true, "audio/mpeg": true, "audio/ogg": true, "audio/wav": true, "audio/webm": true,
}

func (s *Server) getFile(w http.ResponseWriter, r *http.Request) {
	path, meta, err := s.svc.BlobPath(r.PathValue("hash"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	disp := "attachment"
	ctype := "application/octet-stream"
	if inlineTypes[meta.Mime] && r.URL.Query().Get("download") == "" {
		disp, ctype = "inline", meta.Mime
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disp, map[string]string{"filename": meta.Name}))
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; img-src 'self'; media-src 'self'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	http.ServeContent(w, r, "", info.ModTime(), f)
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	ch, cancel := s.svc.Bus.Subscribe()
	defer cancel()
	detach := s.svc.AttachUI()
	defer detach()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	fmt.Fprint(w, "retry: 2000\n\n")
	fl.Flush()
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			fl.Flush()
		case e, ok := <-ch:
			if !ok {
				return // we fell behind; the client reconnects and resyncs
			}
			b, err := json.Marshal(e)
			if err != nil {
				continue
			}
			fmt.Fprintf(w, "data: %s\n\n", b)
			fl.Flush()
		}
	}
}

// ---- helpers ----

func (s *Server) fail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, core.ErrUnknownConv):
		writeErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, core.ErrNotMember), errors.Is(err, core.ErrNotAdmin):
		writeErr(w, http.StatusForbidden, err.Error())
	case errors.Is(err, core.ErrBadRequest):
		writeErr(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, core.ErrTooLarge):
		writeErr(w, http.StatusRequestEntityTooLarge, err.Error())
	default:
		s.logf("api error: %v", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
	}
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// Listen opens the UI listener on 127.0.0.1:port.
func Listen(port int) (net.Listener, error) {
	return net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
}
