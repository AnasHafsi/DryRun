package main

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

// Each entry runs once, in order. PRAGMA user_version records how many have run.
var migrations = []string{`
CREATE TABLE users (
	id INTEGER PRIMARY KEY,
	username TEXT NOT NULL UNIQUE COLLATE NOCASE,
	password_hash TEXT NOT NULL,
	is_staff INTEGER NOT NULL DEFAULT 0,
	is_active INTEGER NOT NULL DEFAULT 1,
	created INTEGER NOT NULL
);
CREATE TABLE sessions (
	id TEXT PRIMARY KEY,
	user_id INTEGER REFERENCES users(id) ON DELETE CASCADE,
	data TEXT NOT NULL DEFAULT '{}',
	expires INTEGER NOT NULL
);
CREATE INDEX sessions_expires ON sessions(expires);
CREATE TABLE login_failures (
	id INTEGER PRIMARY KEY,
	ip TEXT NOT NULL,
	username TEXT NOT NULL,
	at INTEGER NOT NULL
);
CREATE INDEX login_failures_ip ON login_failures(ip, at);
CREATE INDEX login_failures_user ON login_failures(username, at);
CREATE TABLE certifications (
	id INTEGER PRIMARY KEY,
	slug TEXT NOT NULL UNIQUE,
	name TEXT NOT NULL,
	code TEXT NOT NULL,
	exam_questions INTEGER NOT NULL,
	exam_minutes INTEGER NOT NULL,
	pass_percent INTEGER NOT NULL
);
CREATE TABLE domains (
	id INTEGER PRIMARY KEY,
	cert_id INTEGER NOT NULL REFERENCES certifications(id) ON DELETE CASCADE,
	number INTEGER NOT NULL,
	name TEXT NOT NULL,
	weight INTEGER NOT NULL,
	UNIQUE (cert_id, number)
);
CREATE TABLE tasks (
	id INTEGER PRIMARY KEY,
	domain_id INTEGER NOT NULL REFERENCES domains(id) ON DELETE CASCADE,
	code TEXT NOT NULL,
	title TEXT NOT NULL,
	UNIQUE (domain_id, code)
);
CREATE TABLE questions (
	id INTEGER PRIMARY KEY,
	domain_id INTEGER NOT NULL REFERENCES domains(id) ON DELETE CASCADE,
	task_id INTEGER REFERENCES tasks(id) ON DELETE SET NULL,
	key TEXT NOT NULL UNIQUE,
	text TEXT NOT NULL,
	explanation TEXT NOT NULL,
	source_url TEXT NOT NULL,
	reviewed INTEGER NOT NULL DEFAULT 0,
	active INTEGER NOT NULL DEFAULT 1
);
CREATE INDEX questions_domain ON questions(domain_id);
CREATE TABLE choices (
	id INTEGER PRIMARY KEY,
	question_id INTEGER NOT NULL REFERENCES questions(id) ON DELETE CASCADE,
	text TEXT NOT NULL,
	correct INTEGER NOT NULL DEFAULT 0,
	why TEXT NOT NULL DEFAULT ''
);
CREATE INDEX choices_question ON choices(question_id);
CREATE TABLE attempts (
	id INTEGER PRIMARY KEY,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	question_id INTEGER NOT NULL REFERENCES questions(id) ON DELETE CASCADE,
	correct INTEGER NOT NULL,
	created INTEGER NOT NULL
);
CREATE INDEX attempts_user ON attempts(user_id, question_id);
CREATE TABLE exams (
	id INTEGER PRIMARY KEY,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	cert_id INTEGER NOT NULL REFERENCES certifications(id) ON DELETE CASCADE,
	question_ids TEXT NOT NULL,
	answers TEXT NOT NULL DEFAULT '{}',
	started INTEGER NOT NULL,
	deadline INTEGER NOT NULL,
	finished INTEGER,
	score INTEGER
);
CREATE INDEX exams_user ON exams(user_id, cert_id);
`}

func openDB(dir string) (*sql.DB, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	dsn := "file:" + filepath.Join(dir, "dryrun.db") +
		"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	if err := migrate(db); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func migrate(db *sql.DB) error {
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	for i := version; i < len(migrations); i++ {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", i+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}
