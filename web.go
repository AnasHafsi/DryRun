package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"
)

//go:embed all:templates static
var assets embed.FS

type Config struct {
	DataDir        string
	Addr           string
	AppName        string
	BehindProxy    bool
	TrustedOrigins []string
	Location       *time.Location
}

func loadConfig() Config {
	env := func(k, d string) string {
		if v := os.Getenv(k); v != "" {
			return v
		}
		return d
	}
	loc, err := time.LoadLocation(env("TIME_ZONE", "Europe/Paris"))
	if err != nil {
		log.Printf("unknown TIME_ZONE, using UTC: %v", err)
		loc = time.UTC
	}
	cfg := Config{
		DataDir:     env("DATA_DIR", "data"),
		Addr:        env("ADDR", ":8000"),
		AppName:     env("APP_NAME", "DryRun"),
		BehindProxy: os.Getenv("HTTPS") == "1",
		Location:    loc,
	}
	for _, o := range strings.Fields(strings.ReplaceAll(os.Getenv("CSRF_TRUSTED_ORIGINS"), ",", " ")) {
		cfg.TrustedOrigins = append(cfg.TrustedOrigins, o)
	}
	return cfg
}

type App struct {
	db        *sql.DB
	cfg       Config
	pages     map[string]*template.Template
	assetHash map[string]string
	mux       *http.ServeMux
}

func newApp(cfg Config, db *sql.DB) (*App, error) {
	a := &App{db: db, cfg: cfg, pages: map[string]*template.Template{}, assetHash: map[string]string{}}
	a.hashAssets()
	if err := a.parseTemplates(); err != nil {
		return nil, err
	}
	a.routes()
	return a, nil
}

// hashAssets fingerprints css and js, so browsers refetch them after an update.
func (a *App) hashAssets() {
	fs.WalkDir(assets, "static", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !(strings.HasSuffix(p, ".css") || strings.HasSuffix(p, ".js")) {
			return nil
		}
		b, _ := assets.ReadFile(p)
		sum := sha256.Sum256(b)
		a.assetHash[strings.TrimPrefix(p, "static/")] = hex.EncodeToString(sum[:])[:10]
		return nil
	})
}

func (a *App) funcs() template.FuncMap {
	return template.FuncMap{
		"dict": func(kv ...any) map[string]any {
			m := map[string]any{}
			for i := 0; i+1 < len(kv); i += 2 {
				m[kv[i].(string)] = kv[i+1]
			}
			return m
		},
		"sub":   func(a, b int) int { return a - b },
		"add":   func(a, b int) int { return a + b },
		"lower": strings.ToLower,
		"static": func(p string) string {
			if h, ok := a.assetHash[p]; ok {
				return "/static/" + p + "?v=" + h
			}
			return "/static/" + p
		},
		"plural": func(n int, one, many string) string {
			if n == 1 {
				return one
			}
			return many
		},
		"deref":    func(t *time.Time) time.Time { return *t },
		"when":     func(t time.Time) string { return t.In(a.cfg.Location).Format("2 Jan, 15:04") },
		"selected": func(m map[int64]bool, id int64) bool { return m[id] },
	}
}

func (a *App) parseTemplates() error {
	sub, _ := fs.Sub(assets, "templates")
	entries, err := fs.ReadDir(sub, ".")
	if err != nil {
		return err
	}
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, "_") || name == "base.html" {
			continue
		}
		t, err := template.New("base.html").Funcs(a.funcs()).ParseFS(sub, "base.html", "_*.html", name)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		a.pages[name] = t
	}
	// fragments rendered on their own (htmx swaps)
	frag, err := template.New("base.html").Funcs(a.funcs()).ParseFS(sub, "base.html", "_*.html")
	if err != nil {
		return err
	}
	a.pages["fragments"] = frag
	return nil
}

// ---- request context ----------------------------------------------------

type Ctx struct {
	a    *App
	Sess *Session
	User *User
}

func (c *Ctx) render(w http.ResponseWriter, status int, page string, data map[string]any) {
	if data == nil {
		data = map[string]any{}
	}
	data["AppName"] = c.a.cfg.AppName
	data["User"] = c.User
	data["Staff"] = c.User != nil && c.User.IsStaff
	if c.User != nil && c.User.Username != "" {
		data["Initial"] = strings.ToUpper(string([]rune(c.User.Username)[0]))
	}
	var t *template.Template
	name := page
	if strings.HasPrefix(page, "_") {
		t, name = c.a.pages["fragments"], page
	} else {
		t, name = c.a.pages[page], "base.html"
	}
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, name, data); err != nil {
		log.Printf("render %s: %v", page, err)
		http.Error(w, "Something went wrong.", http.StatusInternalServerError)
		return
	}
	c.a.saveSession(w, c.Sess)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	w.Write(buf.Bytes())
}

func (c *Ctx) redirect(w http.ResponseWriter, r *http.Request, to string) {
	c.a.saveSession(w, c.Sess)
	http.Redirect(w, r, to, http.StatusSeeOther)
}

type handler func(w http.ResponseWriter, r *http.Request, c *Ctx)

// open is for pages anyone can see.
func (a *App) open(h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c := &Ctx{a: a, Sess: a.loadSession(r)}
		if c.Sess.UserID != 0 {
			if u, err := a.userByID(c.Sess.UserID); err == nil && u.IsActive {
				c.User = u
			}
		}
		h(w, r, c)
	}
}

// private needs a signed-in user.
func (a *App) private(h handler) http.HandlerFunc {
	return a.open(func(w http.ResponseWriter, r *http.Request, c *Ctx) {
		if c.User == nil {
			next := r.URL.RequestURI()
			http.Redirect(w, r, "/login/?next="+url.QueryEscape(next), http.StatusFound)
			return
		}
		h(w, r, c)
	})
}

// staff needs a signed-in staff user. Others get a 404, so the admin does not advertise itself.
func (a *App) staff(h handler) http.HandlerFunc {
	return a.private(func(w http.ResponseWriter, r *http.Request, c *Ctx) {
		if !c.User.IsStaff {
			http.NotFound(w, r)
			return
		}
		h(w, r, c)
	})
}

func (a *App) notFound(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }

func (a *App) serverError(w http.ResponseWriter, err error) {
	log.Printf("error: %v", err)
	http.Error(w, "Something went wrong.", http.StatusInternalServerError)
}

// fail answers 404 for a missing row and 500 for anything else.
func (a *App) fail(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	a.serverError(w, err)
}

func atoi(s string) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return 0
	}
	return n
}

func atoiDefault(s string, d int) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return d
	}
	return n
}

func pathID(r *http.Request, name string) int64 {
	n, _ := strconv.ParseInt(r.PathValue(name), 10, 64)
	return n
}

// ---- routes -------------------------------------------------------------

func (a *App) routes() {
	m := http.NewServeMux()
	static, _ := fs.Sub(assets, "static")
	files := http.FileServerFS(static)
	m.Handle("GET /static/", http.StripPrefix("/static/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("v") != "" {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "public, max-age=86400")
		}
		files.ServeHTTP(w, r)
	})))

	m.HandleFunc("GET /healthz", a.healthz)
	m.HandleFunc("GET /manifest.webmanifest", a.manifest)

	m.HandleFunc("GET /login/", a.open(a.loginForm))
	m.HandleFunc("POST /login/", a.open(a.loginSubmit))
	m.HandleFunc("POST /logout/", a.open(a.logoutSubmit))
	m.HandleFunc("GET /password/", a.private(a.passwordForm))
	m.HandleFunc("POST /password/", a.private(a.passwordSubmit))
	m.HandleFunc("GET /password/done/", a.private(a.passwordDone))

	m.HandleFunc("GET /{$}", a.private(a.home))
	m.HandleFunc("GET /paths/", a.private(a.paths))
	m.HandleFunc("GET /c/{slug}/{$}", a.private(a.certification))
	m.HandleFunc("GET /c/{slug}/coverage/", a.staff(a.coverage))
	m.HandleFunc("GET /c/{slug}/practice/", a.private(a.practice))
	m.HandleFunc("POST /c/{slug}/exam/", a.private(a.examStart))
	m.HandleFunc("POST /q/{id}/answer/", a.private(a.answer))
	m.HandleFunc("GET /exam/{id}/{$}", a.private(a.examQuestion))
	m.HandleFunc("POST /exam/{id}/{$}", a.private(a.examQuestion))
	m.HandleFunc("POST /exam/{id}/finish/", a.private(a.examFinish))
	m.HandleFunc("GET /exam/{id}/result/", a.private(a.examResult))

	a.adminRoutes(m)
	a.mux = m
}

// Handler wraps the routes with the checks every request needs.
func (a *App) Handler() http.Handler {
	// Cross-site form posts are refused by checking Origin and Sec-Fetch-Site, so pages
	// carry no CSRF tokens.
	csrf := http.NewCrossOriginProtection()
	for _, o := range a.cfg.TrustedOrigins {
		if err := csrf.AddTrustedOrigin(o); err != nil {
			log.Printf("CSRF_TRUSTED_ORIGINS: ignoring %q: %v", o, err)
		}
	}
	h := csrf.Handler(a.mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusWriter{ResponseWriter: w, status: 200}
		hd := rec.Header()
		hd.Set("X-Content-Type-Options", "nosniff")
		hd.Set("X-Frame-Options", "DENY")
		hd.Set("Referrer-Policy", "same-origin")
		defer func() {
			if v := recover(); v != nil {
				log.Printf("panic: %v", v)
				http.Error(rec, "Something went wrong.", http.StatusInternalServerError)
			}
			if r.URL.Path != "/healthz" {
				log.Printf("%s %s %s %d %s", a.clientIP(r), r.Method, r.URL.RequestURI(), rec.status, time.Since(start).Round(time.Millisecond))
			}
		}()
		h.ServeHTTP(rec, r)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (s *statusWriter) WriteHeader(code int) { s.status = code; s.ResponseWriter.WriteHeader(code) }

// ---- small endpoints ----------------------------------------------------

// healthz is for the container health check; it touches the database so a broken volume shows up.
func (a *App) healthz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if err := a.db.PingContext(ctx); err != nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/plain")
	w.Write([]byte("ok"))
}

func (a *App) manifest(w http.ResponseWriter, r *http.Request) {
	s := func(n int) string { return fmt.Sprintf("/static/icon-%d.png", n) }
	w.Header().Set("Content-Type", "application/manifest+json")
	json.NewEncoder(w).Encode(map[string]any{
		"name": a.cfg.AppName, "short_name": a.cfg.AppName, "start_url": "/", "display": "standalone",
		"background_color": "#0d1522", "theme_color": "#0d1522",
		"icons": []map[string]string{
			{"src": s(192), "sizes": "192x192", "type": "image/png"},
			{"src": s(512), "sizes": "512x512", "type": "image/png"},
		},
	})
}

// safeNext only allows paths on this site.
func safeNext(next string) string {
	if strings.HasPrefix(next, "/") && !strings.HasPrefix(next, "//") && !strings.Contains(next, "\\") {
		return next
	}
	return "/"
}

// errNotFound turns a missing result into a not-found error.
func errNotFound(err error) error {
	if err == nil {
		return sql.ErrNoRows
	}
	return err
}
