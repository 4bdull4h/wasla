// Copyright (C) 2026 @coder480 (https://t.me/coder480)
// SPDX-License-Identifier: GPL-3.0-or-later

// وصلة: محادثة ونقل ملفات بين الأجهزة على الشبكة المنزلية.
package main

import (
	"bufio"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

//go:embed web
var webFS embed.FS

const (
	version    = "1.2.1"
	basePort   = 8765
	cookieName = "wasla"
	maxText    = 200_000
	backlog    = 400
)

type Device struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Host   bool   `json:"host"`
	Secret string `json:"secret"`
	Mute   bool   `json:"mute,omitempty"`

	lastNudge time.Time
}

type FileInfo struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	Type   string `json:"type"`
	Stored string `json:"stored"`
}

type Message struct {
	ID    int64     `json:"id"`
	CID   string    `json:"cid"`
	Dev   string    `json:"dev"`
	Name  string    `json:"name"`
	Text  string    `json:"text,omitempty"`
	Nudge string    `json:"nudge,omitempty"`
	File  *FileInfo `json:"file,omitempty"`
	TS    int64     `json:"ts"`
}

type state struct {
	HostToken string    `json:"hostToken"`
	LastID    int64     `json:"lastId"`
	Devices   []*Device `json:"devices"`
}

type client struct {
	dev *Device
	ch  chan []byte
}

type App struct {
	mu        sync.Mutex
	dataDir   string
	filesDir  string
	st        state
	msgs      []*Message
	cids      map[string]*Message
	clients   map[*client]bool
	joinToken string
	pin       string
	fails     []time.Time
	port      int
	quit      chan struct{}
	quitOnce  sync.Once
}

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func eq(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

func (a *App) newCodes() {
	n, _ := rand.Int(rand.Reader, big.NewInt(1_000_000))
	a.pin = fmt.Sprintf("%06d", n.Int64())
	a.joinToken = randHex(16)
}

func (a *App) saveState() error {
	b, _ := json.MarshalIndent(a.st, "", " ")
	p := filepath.Join(a.dataDir, "state.json")
	if err := os.WriteFile(p+".tmp", b, 0o600); err != nil {
		return err
	}
	return os.Rename(p+".tmp", p)
}

func (a *App) load() error {
	if b, err := os.ReadFile(filepath.Join(a.dataDir, "state.json")); err == nil {
		if err := json.Unmarshal(b, &a.st); err != nil {
			return fmt.Errorf("ملف الإعدادات تالف: %w", err)
		}
	}
	if a.st.HostToken == "" {
		a.st.HostToken = randHex(24)
	}
	if f, err := os.Open(filepath.Join(a.dataDir, "messages.jsonl")); err == nil {
		defer f.Close()
		sc := bufio.NewScanner(f)
		sc.Buffer(nil, 8<<20)
		for sc.Scan() {
			m := &Message{}
			if json.Unmarshal(sc.Bytes(), m) == nil && m.ID > 0 {
				a.msgs = append(a.msgs, m)
				a.cids[m.Dev+m.CID] = m
				a.st.LastID = max(a.st.LastID, m.ID)
			}
		}
	}
	return a.saveState()
}

// add يحفظ الرسالة ويبثها. تكرار الإرسال بنفس cid لا ينشئ رسالة ثانية.
func (a *App) add(d *Device, m *Message) (*Message, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if old := a.cids[d.ID+m.CID]; old != nil {
		return old, nil
	}
	m.ID, m.Dev, m.Name, m.TS = a.st.LastID+1, d.ID, d.Name, time.Now().UnixMilli()
	line, _ := json.Marshal(m)
	f, err := os.OpenFile(filepath.Join(a.dataDir, "messages.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	_, err = f.Write(append(line, '\n'))
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return nil, err
	}
	a.st.LastID = m.ID
	a.msgs = append(a.msgs, m)
	a.cids[d.ID+m.CID] = m
	a.broadcast("msg", m)
	return m, nil
}

func event(kind string, v any) []byte {
	b, _ := json.Marshal(v)
	return []byte("event: " + kind + "\ndata: " + string(b) + "\n\n")
}

// broadcast يُستدعى والقفل مأخوذ.
func (a *App) broadcast(kind string, v any) {
	b := event(kind, v)
	for c := range a.clients {
		select {
		case c.ch <- b:
		default: // جهاز بطيء: نقطعه وسيعود ويأخذ ما فاته
			delete(a.clients, c)
			close(c.ch)
		}
	}
}

type devView struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Host   bool   `json:"host"`
	Online bool   `json:"online"`
}

func (a *App) deviceViews() []devView {
	on := map[string]bool{}
	for c := range a.clients {
		on[c.dev.ID] = true
	}
	out := []devView{}
	for _, d := range a.st.Devices {
		out = append(out, devView{d.ID, d.Name, d.Host, on[d.ID]})
	}
	return out
}

func (a *App) device(r *http.Request) *Device {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, d := range a.st.Devices {
		if eq(d.Secret, c.Value) {
			return d
		}
	}
	return nil
}

func guessName(ua string, host bool) string {
	switch {
	case host:
		if h, err := os.Hostname(); err == nil && h != "" {
			return h
		}
		return "الكمبيوتر"
	case strings.Contains(ua, "iPhone"):
		return "آيفون"
	case strings.Contains(ua, "iPad"):
		return "آيباد"
	case strings.Contains(ua, "Android"):
		return "جوال أندرويد"
	case strings.Contains(ua, "Windows"):
		return "كمبيوتر ويندوز"
	case strings.Contains(ua, "Macintosh"):
		return "ماك"
	}
	return "جهاز"
}

func (a *App) pair(w http.ResponseWriter, r *http.Request, host bool) error {
	if d := a.device(r); d != nil && d.Host == host {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	d := &Device{ID: randHex(6), Secret: randHex(24), Host: host, Name: guessName(r.UserAgent(), host)}
	if host { // للكمبيوتر هوية واحدة حتى لو فُتح من متصفح آخر
		for _, old := range a.st.Devices {
			if old.Host {
				d = old
			}
		}
	}
	found := false
	for _, x := range a.st.Devices {
		found = found || x == d
	}
	if !found {
		a.st.Devices = append(a.st.Devices, d)
		if err := a.saveState(); err != nil {
			return err
		}
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: d.Secret, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteLaxMode, MaxAge: 365 * 24 * 3600})
	a.broadcast("devices", a.deviceViews())
	return nil
}

func reply(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, msg string) {
	reply(w, code, map[string]string{"error": msg})
}

// guard يمنع مواقع الإنترنت من مخاطبة البرنامج عبر متصفحك.
func guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := r.Host
		if x, _, err := net.SplitHostPort(h); err == nil {
			h = x
		}
		if h != "localhost" && net.ParseIP(strings.Trim(h, "[]")) == nil {
			http.Error(w, "bad host", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			u, err := url.Parse(r.Header.Get("Origin"))
			if err != nil || u.Host == "" || u.Host != r.Host {
				http.Error(w, "bad origin", http.StatusForbidden)
				return
			}
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' blob: data:; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'")
		next.ServeHTTP(w, r)
	})
}

type handler func(http.ResponseWriter, *http.Request, *Device)

func (a *App) auth(h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		d := a.device(r)
		if d == nil {
			fail(w, 401, "هذا الجهاز غير مقترن")
			return
		}
		h(w, r, d)
	}
}

func (a *App) hostOnly(h handler) http.HandlerFunc {
	return a.auth(func(w http.ResponseWriter, r *http.Request, d *Device) {
		if !d.Host {
			fail(w, 403, "هذا الإجراء من الكمبيوتر الرئيسي فقط")
			return
		}
		h(w, r, d)
	})
}

func (a *App) routes() http.Handler {
	mux := http.NewServeMux()
	sub, _ := fs.Sub(webFS, "web")
	mux.Handle("GET /", http.FileServerFS(sub))
	mux.HandleFunc("GET /api/ping", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 200, map[string]string{"app": "wasla", "version": version})
	})

	mux.HandleFunc("GET /h/{token}", func(w http.ResponseWriter, r *http.Request) {
		if !eq(r.PathValue("token"), a.st.HostToken) {
			http.Error(w, "forbidden", 403)
			return
		}
		if err := a.pair(w, r, true); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		http.Redirect(w, r, "/", http.StatusSeeOther)
	})
	mux.HandleFunc("GET /j/{token}", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		ok := eq(r.PathValue("token"), a.joinToken)
		a.mu.Unlock()
		if ok && a.device(r) == nil {
			if err := a.pair(w, r, false); err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
		}
		http.Redirect(w, r, "/", http.StatusSeeOther)
	})
	mux.HandleFunc("POST /api/pin", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Pin string }
		json.NewDecoder(http.MaxBytesReader(w, r.Body, 1000)).Decode(&in)
		a.mu.Lock()
		cut := time.Now().Add(-5 * time.Minute)
		keep := a.fails[:0]
		for _, t := range a.fails {
			if t.After(cut) {
				keep = append(keep, t)
			}
		}
		a.fails = keep
		locked := len(a.fails) >= 8
		ok := !locked && eq(in.Pin, a.pin)
		if !ok && !locked {
			a.fails = append(a.fails, time.Now())
		}
		a.mu.Unlock()
		if locked {
			fail(w, 429, "محاولات كثيرة. انتظر خمس دقائق ثم أعد المحاولة، أو امسح رمز QR.")
			return
		}
		if !ok {
			fail(w, 403, "الرمز غير صحيح. تأكد من الأرقام الظاهرة على الكمبيوتر.")
			return
		}
		if err := a.pair(w, r, false); err != nil {
			fail(w, 500, err.Error())
			return
		}
		reply(w, 200, map[string]bool{"ok": true})
	})

	mux.HandleFunc("GET /api/me", a.auth(func(w http.ResponseWriter, r *http.Request, d *Device) {
		reply(w, 200, map[string]any{"id": d.ID, "name": d.Name, "host": d.Host, "mute": d.Mute, "nativeSound": d.Host && nativeSound})
	}))
	mux.HandleFunc("GET /api/events", a.auth(a.events))
	mux.HandleFunc("POST /api/send", a.auth(func(w http.ResponseWriter, r *http.Request, d *Device) {
		var in struct{ CID, Text string }
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 6*maxText)).Decode(&in) != nil || strings.TrimSpace(in.Text) == "" || in.CID == "" || len(in.CID) > 64 {
			fail(w, 400, "الرسالة فارغة أو غير صالحة")
			return
		}
		if utf8.RuneCountInString(in.Text) > maxText {
			fail(w, 413, "الرسالة طويلة جداً. أرسلها كملف نصي.")
			return
		}
		m, err := a.add(d, &Message{CID: in.CID, Text: in.Text})
		if err != nil {
			fail(w, 500, "تعذر حفظ الرسالة: "+err.Error())
			return
		}
		reply(w, 200, m)
	}))
	mux.HandleFunc("POST /api/nudge", a.auth(a.nudge))
	mux.HandleFunc("POST /api/mute", a.auth(func(w http.ResponseWriter, r *http.Request, d *Device) {
		var in struct{ Mute bool }
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1000)).Decode(&in) != nil {
			fail(w, 400, "طلب غير صالح")
			return
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		d.Mute = in.Mute
		if err := a.saveState(); err != nil {
			fail(w, 500, err.Error())
			return
		}
		reply(w, 200, in)
	}))
	mux.HandleFunc("POST /api/upload", a.auth(a.upload))
	mux.HandleFunc("GET /f/{id}", a.auth(a.download))
	mux.HandleFunc("GET /api/files", a.auth(a.listShared))
	mux.HandleFunc("GET /s/{name}", a.auth(a.downloadShared))
	mux.HandleFunc("POST /api/name", a.auth(func(w http.ResponseWriter, r *http.Request, d *Device) {
		var in struct{ Name string }
		json.NewDecoder(http.MaxBytesReader(w, r.Body, 2000)).Decode(&in)
		n := []rune(strings.TrimSpace(in.Name))
		if len(n) == 0 || len(n) > 30 {
			fail(w, 400, "اكتب اسماً من 1 إلى 30 حرفاً")
			return
		}
		a.mu.Lock()
		d.Name = string(n)
		err := a.saveState()
		a.broadcast("devices", a.deviceViews())
		a.mu.Unlock()
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		reply(w, 200, map[string]string{"name": string(n)})
	}))

	mux.HandleFunc("GET /api/pairing", a.hostOnly(func(w http.ResponseWriter, r *http.Request, d *Device) {
		a.mu.Lock()
		defer a.mu.Unlock()
		reply(w, 200, map[string]any{"pin": a.pin, "token": a.joinToken, "ips": lanIPs(), "port": a.port, "folder": a.filesDir})
	}))
	mux.HandleFunc("POST /api/remove", a.hostOnly(func(w http.ResponseWriter, r *http.Request, d *Device) {
		var in struct{ ID string }
		json.NewDecoder(http.MaxBytesReader(w, r.Body, 1000)).Decode(&in)
		a.mu.Lock()
		defer a.mu.Unlock()
		keep := []*Device{}
		for _, x := range a.st.Devices {
			if x.Host || x.ID != in.ID {
				keep = append(keep, x)
			}
		}
		a.st.Devices = keep
		for c := range a.clients {
			if c.dev.ID == in.ID && !c.dev.Host {
				delete(a.clients, c)
				close(c.ch)
			}
		}
		a.newCodes() // حتى لا يعود الجهاز بالرمز القديم
		if err := a.saveState(); err != nil {
			fail(w, 500, err.Error())
			return
		}
		a.broadcast("devices", a.deviceViews())
		reply(w, 200, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("POST /api/clear", a.hostOnly(func(w http.ResponseWriter, r *http.Request, d *Device) {
		a.mu.Lock()
		defer a.mu.Unlock()
		if err := a.saveState(); err != nil {
			fail(w, 500, err.Error())
			return
		}
		if err := os.Remove(filepath.Join(a.dataDir, "messages.jsonl")); err != nil && !errors.Is(err, os.ErrNotExist) {
			fail(w, 500, err.Error())
			return
		}
		a.msgs, a.cids = nil, map[string]*Message{}
		a.broadcast("clear", true)
		reply(w, 200, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("POST /api/folder", a.hostOnly(func(w http.ResponseWriter, r *http.Request, d *Device) {
		openFolder(a.filesDir)
		reply(w, 200, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("POST /api/quit", a.hostOnly(func(w http.ResponseWriter, r *http.Request, d *Device) {
		reply(w, 200, map[string]bool{"ok": true})
		a.quitOnce.Do(func() { time.AfterFunc(400*time.Millisecond, func() { close(a.quit) }) })
	}))
	return guard(mux)
}

var tones = []string{"bell", "horn", "chime", "knock"}

// nudge ينبّه الأجهزة الأخرى بنغمة وبطاقة على الشاشة.
func (a *App) nudge(w http.ResponseWriter, r *http.Request, d *Device) {
	var in struct{ CID, Tone string }
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1000)).Decode(&in) != nil || !slices.Contains(tones, in.Tone) || in.CID == "" || len(in.CID) > 64 {
		fail(w, 400, "طلب غير صالح")
		return
	}
	a.mu.Lock()
	if time.Since(d.lastNudge) < 4*time.Second {
		a.mu.Unlock()
		fail(w, 429, "أرسلت تنبيهاً للتو. انتظر لحظات.")
		return
	}
	d.lastNudge = time.Now()
	reached, hostOpen, hostMute := false, false, false
	for c := range a.clients {
		reached = reached || c.dev.ID != d.ID
		hostOpen = hostOpen || c.dev.Host
	}
	for _, x := range a.st.Devices {
		if x.Host {
			hostMute = x.Mute
		}
	}
	a.mu.Unlock()
	// النص يظهر في الصفحات التي لم تُحدَّث بعد
	if _, err := a.add(d, &Message{CID: in.CID, Text: "🔔 تنبيه", Nudge: in.Tone}); err != nil {
		fail(w, 500, "تعذر إرسال التنبيه: "+err.Error())
		return
	}
	if !d.Host && nativeSound {
		reached = true
		if !hostMute {
			playSound(filepath.Join(a.dataDir, "sounds", in.Tone+".wav"))
		}
		if hostOpen {
			raiseWindow()
		} else {
			openWindow(fmt.Sprintf("http://localhost:%d/h/%s", a.port, a.st.HostToken))
		}
	}
	reply(w, 200, map[string]bool{"reached": reached})
}

func (a *App) writeSounds() {
	dir := filepath.Join(a.dataDir, "sounds")
	os.MkdirAll(dir, 0o700)
	for _, t := range tones {
		if b, err := webFS.ReadFile("web/sounds/" + t + ".wav"); err == nil {
			os.WriteFile(filepath.Join(dir, t+".wav"), b, 0o600)
		}
	}
}

func (a *App) events(w http.ResponseWriter, r *http.Request, d *Device) {
	fl, ok := w.(http.Flusher)
	if !ok {
		fail(w, 500, "stream")
		return
	}
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	c := &client{dev: d, ch: make(chan []byte, 64)}
	a.mu.Lock()
	i := sort.Search(len(a.msgs), func(i int) bool { return a.msgs[i].ID > after })
	if after == 0 {
		i = max(i, len(a.msgs)-backlog)
	}
	cleared := len(a.msgs) == 0 || a.msgs[0].ID > after
	missed := append([]*Message{}, a.msgs[i:]...)
	a.clients[c] = true
	a.broadcast("devices", a.deviceViews())
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		if a.clients[c] {
			delete(a.clients, c)
			close(c.ch)
		}
		a.broadcast("devices", a.deviceViews())
		a.mu.Unlock()
	}()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	if after > 0 && cleared { // مُسحت المحادثة أثناء غياب هذا الجهاز
		w.Write(event("clear", true))
	}
	w.Write(event("version", version))
	w.Write(event("history", missed))
	fl.Flush()
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	rc := http.NewResponseController(w)
	for {
		var b []byte
		select {
		case <-r.Context().Done():
			return
		case <-a.quit:
			return
		case <-tick.C:
			b = event("ping", 1)
		case x, open := <-c.ch:
			if !open {
				return
			}
			b = x
		}
		rc.SetWriteDeadline(time.Now().Add(15 * time.Second)) // يكشف الجوال الذي خرج من الشبكة
		if _, err := w.Write(b); err != nil {
			return
		}
		fl.Flush()
	}
}

var reserved = map[string]bool{"CON": true, "PRN": true, "AUX": true, "NUL": true}

func safeName(s string) string {
	s = strings.Map(func(r rune) rune {
		// محارف التحكم وعلامات قلب الاتجاه التي تخفي الامتداد الحقيقي
		if r < 32 || r == 127 || (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) || r == 0x200E || r == 0x200F || r == utf8.RuneError {
			return -1
		}
		if strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, s)
	s = strings.Trim(s, " .")
	ext := filepath.Ext(s)
	if len([]rune(ext)) > 16 {
		ext = ""
	}
	stem := []rune(strings.TrimSuffix(s, ext))
	if len(stem) > 120 {
		stem = stem[:120]
	}
	st := string(stem)
	up := strings.ToUpper(strings.SplitN(st, ".", 2)[0])
	if reserved[up] || (len(up) == 4 && (strings.HasPrefix(up, "COM") || strings.HasPrefix(up, "LPT"))) {
		st = "_" + st
	}
	if st == "" {
		st = "ملف"
	}
	return st + ext
}

// reserve يحجز اسماً غير مستخدم دون الكتابة فوق ملف موجود.
func (a *App) reserve(name string) (string, error) {
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 1; i < 10000; i++ {
		n := name
		if i > 1 {
			n = fmt.Sprintf("%s (%d)%s", stem, i, ext)
		}
		f, err := os.OpenFile(filepath.Join(a.filesDir, n), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			return n, f.Close()
		}
		if !errors.Is(err, os.ErrExist) {
			return "", err
		}
	}
	return "", errors.New("تعذر اختيار اسم للملف")
}

func (a *App) upload(w http.ResponseWriter, r *http.Request, d *Device) {
	raw, err := url.PathUnescape(r.Header.Get("X-Name"))
	cid := r.Header.Get("X-Cid")
	if err != nil || cid == "" || len(cid) > 64 || r.ContentLength < 0 {
		fail(w, 400, "طلب غير صالح")
		return
	}
	name := safeName(raw)
	if err := os.MkdirAll(a.filesDir, 0o755); err != nil {
		fail(w, 500, "تعذر فتح مجلد الحفظ: "+err.Error())
		return
	}
	tmp, err := os.CreateTemp(a.filesDir, ".wasla-*.part")
	if err != nil {
		fail(w, 500, "تعذر إنشاء الملف: "+err.Error())
		return
	}
	defer os.Remove(tmp.Name())
	n, err := io.CopyBuffer(struct{ io.Writer }{tmp}, r.Body, make([]byte, 1<<20))
	if e := tmp.Close(); err == nil {
		err = e
	}
	if err != nil || n != r.ContentLength {
		fail(w, 500, "لم يكتمل نقل الملف. تحقق من الاتصال والمساحة المتاحة.")
		return
	}
	stored, err := a.reserve(name)
	if err == nil {
		err = os.Rename(tmp.Name(), filepath.Join(a.filesDir, stored))
		if err != nil {
			os.Remove(filepath.Join(a.filesDir, stored))
		} else {
			os.Chmod(filepath.Join(a.filesDir, stored), 0o644)
		}
	}
	if err != nil {
		fail(w, 500, "تعذر حفظ الملف: "+err.Error())
		return
	}
	m, err := a.add(d, &Message{CID: cid, File: &FileInfo{Name: name, Size: n, Type: typeOf(name), Stored: stored}})
	if err != nil {
		fail(w, 500, "تعذر حفظ الرسالة: "+err.Error())
		return
	}
	reply(w, 200, m)
}

// لا يُعرض داخل المتصفح إلا هذه الأنواع، وما سواها يُنزَّل فقط.
var inline = map[string]string{
	".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".png": "image/png", ".gif": "image/gif", ".webp": "image/webp",
	".mp4": "video/mp4", ".webm": "video/webm", ".mov": "video/quicktime",
	".mp3": "audio/mpeg", ".m4a": "audio/mp4", ".ogg": "audio/ogg", ".wav": "audio/wav",
}

func typeOf(name string) string { return inline[strings.ToLower(filepath.Ext(name))] }

func (a *App) download(w http.ResponseWriter, r *http.Request, d *Device) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var fi *FileInfo
	a.mu.Lock()
	for _, m := range a.msgs {
		if m.ID == id {
			fi = m.File
		}
	}
	a.mu.Unlock()
	if fi == nil {
		http.Error(w, "الملف غير موجود", 404)
		return
	}
	f, err := os.Open(filepath.Join(a.filesDir, filepath.Base(fi.Stored)))
	if err != nil {
		http.Error(w, "الملف نُقل أو حُذف من مجلد وصلة على الكمبيوتر", 404)
		return
	}
	defer f.Close()
	s, err := f.Stat()
	if err != nil {
		http.Error(w, "تعذر فتح الملف", 500)
		return
	}
	ct, disp := typeOf(fi.Name), "attachment"
	if ct != "" && r.URL.Query().Has("v") {
		disp = "inline"
	}
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("Content-Disposition", disp+"; filename*=UTF-8''"+strings.ReplaceAll(url.QueryEscape(fi.Name), "+", "%20"))
	http.ServeContent(w, r, "", s.ModTime(), f)
}

type sharedFile struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
	TS   int64  `json:"ts"`
}

// listShared يعرض كل ما في المجلد المشترك، حتى الملفات التي وُضعت فيه يدوياً.
func (a *App) listShared(w http.ResponseWriter, r *http.Request, d *Device) {
	es, err := os.ReadDir(a.filesDir)
	if err != nil {
		fail(w, 500, "تعذر فتح المجلد المشترك: "+err.Error())
		return
	}
	out := []sharedFile{}
	for _, e := range es {
		if i, err := e.Info(); err == nil && i.Mode().IsRegular() && sharable(e.Name()) {
			out = append(out, sharedFile{e.Name(), i.Size(), i.ModTime().UnixMilli()})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TS > out[j].TS })
	reply(w, 200, out)
}

func sharable(n string) bool {
	return n != "" && !strings.HasPrefix(n, ".") && !strings.ContainsAny(n, `/\:`) && !strings.EqualFold(n, "desktop.ini")
}

func (a *App) downloadShared(w http.ResponseWriter, r *http.Request, d *Device) {
	n := r.PathValue("name")
	p := filepath.Join(a.filesDir, n)
	i, err := os.Lstat(p)
	if !sharable(n) || err != nil || !i.Mode().IsRegular() {
		http.Error(w, "الملف غير موجود في المجلد المشترك", 404)
		return
	}
	f, err := os.Open(p)
	if err != nil {
		http.Error(w, "تعذر فتح الملف", 500)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+strings.ReplaceAll(url.QueryEscape(n), "+", "%20"))
	http.ServeContent(w, r, "", i.ModTime(), f)
}

// lanIPs يعيد عناوين الشبكة، والأول هو المستخدم فعلياً. تُؤخَّر محولات VMware وWSL.
func lanIPs() []string {
	main := ""
	if c, err := net.Dial("udp4", "192.0.2.1:9"); err == nil { // لا يرسل شيئاً، فقط يختار المسار
		main = c.LocalAddr().(*net.UDPAddr).IP.String()
		c.Close()
	}
	type cand struct {
		ip   string
		rank int
	}
	var cs []cand
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		l := strings.ToLower(i.Name)
		rank := 1
		for _, v := range []string{"vmware", "vethernet", "virtualbox", "docker", "wsl", "tailscale", "tap", "tun", "wireguard", "vpn"} {
			if strings.Contains(l, v) {
				rank = 3
			}
		}
		as, _ := i.Addrs()
		for _, x := range as {
			n, ok := x.(*net.IPNet)
			if !ok || n.IP.To4() == nil || !n.IP.IsGlobalUnicast() {
				continue
			}
			k := rank
			if !n.IP.IsPrivate() {
				k = max(k, 2)
			}
			if n.IP.String() == main && rank == 1 && n.IP.IsPrivate() {
				k = 0
			}
			cs = append(cs, cand{n.IP.String(), k})
		}
	}
	sort.SliceStable(cs, func(i, j int) bool { return cs[i].rank < cs[j].rank })
	out := []string{}
	for _, c := range cs {
		out = append(out, c.ip)
	}
	return out
}

// quitOld يوقف نسخة مختلفة ما زالت تعمل حتى تحل هذه محلها.
func quitOld(port int, token string) bool {
	jar, _ := cookiejar.New(nil)
	c := http.Client{Timeout: 2 * time.Second, Jar: jar, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	r, err := c.Get(base + "/h/" + token)
	if err != nil {
		return false
	}
	r.Body.Close()
	q, _ := http.NewRequest("POST", base+"/api/quit", strings.NewReader("{}"))
	q.Header.Set("Origin", base)
	if r, err = c.Do(q); err != nil {
		return false
	}
	r.Body.Close()
	for i := 0; r.StatusCode == 200 && i < 30; i++ {
		time.Sleep(200 * time.Millisecond)
		if ok, _ := isWasla(port); !ok {
			return true
		}
	}
	return false
}

func isWasla(port int) (bool, string) {
	c := http.Client{Timeout: 700 * time.Millisecond, Transport: &http.Transport{Proxy: nil}}
	r, err := c.Get(fmt.Sprintf("http://127.0.0.1:%d/api/ping", port))
	if err != nil {
		return false, ""
	}
	defer r.Body.Close()
	var v map[string]string
	json.NewDecoder(io.LimitReader(r.Body, 200)).Decode(&v)
	return v["app"] == "wasla", v["version"]
}

func run() error {
	cfg, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	a := &App{dataDir: filepath.Join(cfg, "Wasla"), filesDir: filepath.Join(home, "Downloads", "Wasla"),
		cids: map[string]*Message{}, clients: map[*client]bool{}, quit: make(chan struct{})}
	if err := os.MkdirAll(a.dataDir, 0o700); err != nil {
		return err
	}
	if err := os.MkdirAll(a.filesDir, 0o755); err != nil {
		return err
	}
	if lf, err := os.OpenFile(filepath.Join(a.dataDir, "log.txt"), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600); err == nil {
		log.SetOutput(lf)
	}
	noBrowser := os.Getenv("WASLA_NO_BROWSER") != ""
	for p := basePort; p < basePort+10; p++ {
		if ok, ver := isWasla(p); ok { // يعمل مسبقاً: افتح نافذته فقط
			var st state
			b, err := os.ReadFile(filepath.Join(a.dataDir, "state.json"))
			if err == nil {
				err = json.Unmarshal(b, &st)
			}
			if err == nil && ver != version && quitOld(p, st.HostToken) {
				break
			}
			if err == nil && !noBrowser {
				openWindow(fmt.Sprintf("http://localhost:%d/h/%s", p, st.HostToken))
			}
			return err
		}
	}
	if err := a.load(); err != nil {
		return err
	}
	if old, _ := filepath.Glob(filepath.Join(a.filesDir, ".wasla-*.part")); old != nil {
		for _, p := range old {
			os.Remove(p)
		}
	}
	a.writeSounds()
	a.newCodes()
	var ln net.Listener
	for p := basePort; p < basePort+10; p++ {
		if ln, err = net.Listen("tcp4", fmt.Sprintf(":%d", p)); err == nil {
			a.port = p
			break
		}
	}
	if ln == nil {
		return fmt.Errorf("كل المنافذ من %d إلى %d مشغولة: %w", basePort, basePort+9, err)
	}
	srv := &http.Server{Handler: a.routes(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	if !noBrowser {
		openWindow(fmt.Sprintf("http://localhost:%d/h/%s", a.port, a.st.HostToken))
	}
	select {
	case err := <-errc:
		return err
	case <-a.quit:
		return srv.Close()
	}
}

func main() {
	if err := run(); err != nil {
		log.Print(err)
		showError("تعذر تشغيل وصلة.\n\n" + err.Error())
		os.Exit(1)
	}
}
