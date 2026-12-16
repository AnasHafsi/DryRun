package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"log"
	"math/big"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

const usage = `DryRun: practice app for certification exams

Usage: dryrun [command]

  serve                       start the web server (default)
  import [--update]           load question packs into the database
  backup [--keep N]           copy the database into DATA_DIR/backups
  import-django FILE          copy people, answers and edits from the Python version's database
  unlock                      clear login lockouts
  user add NAME [--staff] [--password P]
  user passwd NAME [--password P]
  user list
  healthcheck                 exit 0 if the running server answers
`

func main() {
	log.SetFlags(log.LstdFlags)
	args := os.Args[1:]
	cmd := "serve"
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}
	cfg := loadConfig()
	if cmd == "healthcheck" {
		os.Exit(healthcheck(cfg))
	}
	if cmd == "help" || cmd == "-h" || cmd == "--help" {
		fmt.Print(usage)
		return
	}
	db, err := openDB(cfg.DataDir)
	if err != nil {
		log.Fatalf("database: %v", err)
	}
	defer db.Close()
	a, err := newApp(cfg, db)
	if err != nil {
		log.Fatalf("start: %v", err)
	}
	switch cmd {
	case "serve":
		a.serve()
	case "import":
		fs := flag.NewFlagSet("import", flag.ExitOnError)
		update := fs.Bool("update", false, "overwrite existing questions from the files")
		fs.Parse(args)
		report, err := a.importPacks(*update)
		fmt.Print(report)
		if err != nil {
			log.Fatal(err)
		}
	case "backup":
		fs := flag.NewFlagSet("backup", flag.ExitOnError)
		keep := fs.Int("keep", 14, "how many backups to keep")
		fs.Parse(args)
		p, err := a.backup(*keep)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println("backup written to", p)
	case "unlock":
		if _, err := a.db.Exec(`DELETE FROM login_failures`); err != nil {
			log.Fatal(err)
		}
		fmt.Println("login lockouts cleared")
	case "import-django":
		if len(args) != 1 {
			log.Fatal("usage: dryrun import-django PATH-TO-db.sqlite3")
		}
		report, err := a.importDjango(args[0])
		fmt.Print(report)
		if err != nil {
			log.Fatal(err)
		}
	case "user":
		a.userCommand(args)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", cmd, usage)
		os.Exit(2)
	}
}

func (a *App) serve() {
	report, err := a.importPacks(false)
	if err != nil {
		log.Fatalf("question packs: %v", err)
	}
	log.Print(strings.TrimSpace(report))
	if err := a.bootstrap(); err != nil {
		log.Fatalf("first admin: %v", err)
	}
	a.cleanup()
	srv := &http.Server{
		Addr:              a.cfg.Addr,
		Handler:           a.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go func() {
		t := time.NewTicker(time.Hour)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				a.cleanup()
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(shutdown)
	}()
	log.Printf("%s listening on %s", a.cfg.AppName, a.cfg.Addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}

// bootstrap creates the first admin when there are no users yet.
func (a *App) bootstrap() error {
	n, err := a.userCount()
	if err != nil || n > 0 {
		return err
	}
	name := os.Getenv("ADMIN_USER")
	if name == "" {
		name = "admin"
	}
	password := os.Getenv("ADMIN_PASSWORD")
	generated := password == ""
	if generated {
		password = randomPassword()
	}
	if _, err := a.createUser(name, password, true); err != nil {
		return err
	}
	if generated {
		line := strings.Repeat("=", 60)
		log.Printf("\n%s\nFirst run: created the admin account\n  username: %s\n  password: %s\nThis password is shown once. Change it at /password/.\n%s",
			line, name, password, line)
	} else {
		log.Printf("First run: created the admin account %q", name)
	}
	return nil
}

func randomPassword() string {
	const letters = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	out := make([]byte, 16)
	for i := range out {
		n, _ := rand.Int(rand.Reader, big.NewInt(int64(len(letters))))
		out[i] = letters[n.Int64()]
	}
	return string(out)
}

func (a *App) backup(keep int) (string, error) {
	dir := filepath.Join(a.cfg.DataDir, "backups")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	dest := filepath.Join(dir, "db-"+time.Now().Format("20060102-150405")+".sqlite3")
	if _, err := a.db.Exec(`VACUUM INTO ?`, dest); err != nil {
		return "", err
	}
	entries, _ := filepath.Glob(filepath.Join(dir, "db-*.sqlite3"))
	sort.Strings(entries)
	for len(entries) > keep && keep > 0 {
		os.Remove(entries[0])
		entries = entries[1:]
	}
	return dest, nil
}

func healthcheck(cfg Config) int {
	addr := cfg.Addr
	if strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1" + addr
	}
	client := http.Client{Timeout: 4 * time.Second}
	resp, err := client.Get("http://" + addr + "/healthz")
	if err != nil {
		return 1
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return 1
	}
	return 0
}

func (a *App) userCommand(args []string) {
	if len(args) == 0 {
		fmt.Print(usage)
		os.Exit(2)
	}
	sub, rest := args[0], args[1:]
	fs := flag.NewFlagSet("user "+sub, flag.ExitOnError)
	staff := fs.Bool("staff", false, "make this an admin")
	password := fs.String("password", "", "password (generated and shown if left out)")
	// the name comes first, so flags can follow it
	var name string
	if sub != "list" && len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		name, rest = rest[0], rest[1:]
	}
	fs.Parse(rest)
	switch sub {
	case "add", "passwd":
		if name == "" {
			log.Fatalf("usage: dryrun user %s NAME [--password P]", sub)
		}
		generated := *password == ""
		pw := *password
		if generated {
			pw = randomPassword()
		}
		if sub == "add" {
			if _, err := a.createUser(name, pw, *staff); err != nil {
				log.Fatal(err)
			}
		} else {
			var id int64
			if err := a.db.QueryRow(`SELECT id FROM users WHERE username = ?`, name).Scan(&id); err != nil {
				log.Fatalf("no user called %q", name)
			}
			if msg := validatePassword(pw, name); msg != "" {
				log.Fatal(msg)
			}
			if err := a.setPassword(id, pw); err != nil {
				log.Fatal(err)
			}
			a.db.Exec(`DELETE FROM sessions WHERE user_id = ?`, id)
		}
		if generated {
			fmt.Printf("%s: password %s\n", name, pw)
		} else {
			fmt.Printf("%s: done\n", name)
		}
	case "list":
		rows, err := a.db.Query(`SELECT username, is_staff, is_active FROM users ORDER BY username`)
		if err != nil {
			log.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var u string
			var s, act int
			rows.Scan(&u, &s, &act)
			flags := []string{}
			if s == 1 {
				flags = append(flags, "admin")
			}
			if act == 0 {
				flags = append(flags, "disabled")
			}
			fmt.Printf("%-24s %s\n", u, strings.Join(flags, ", "))
		}
	default:
		fmt.Print(usage)
		os.Exit(2)
	}
}

var _ = sql.ErrNoRows
