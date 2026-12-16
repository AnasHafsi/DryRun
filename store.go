package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

type Cert struct {
	ID            int64
	Slug, Name    string
	Code          string
	ExamQuestions int
	ExamMinutes   int
	PassPercent   int
	Total         int // active questions, filled by listCerts
}

type Domain struct {
	ID, CertID int64
	Number     int
	Name       string
	Weight     int
}

type Task struct {
	ID, DomainID int64
	Code, Title  string
}

type Choice struct {
	ID, QuestionID int64
	Text           string
	Correct        bool
	Why            string
}

type Question struct {
	ID               int64
	DomainID         int64
	TaskID           sql.NullInt64
	Key, Text, Expl  string
	SourceURL        string
	Reviewed, Active bool
	Choices          []Choice
	Task             *Task
	Domain           *Domain
}

func (q *Question) Explanation() string { return q.Expl }

// CorrectIDs is the set of right choices.
func (q *Question) CorrectIDs() map[int64]bool {
	m := map[int64]bool{}
	for _, c := range q.Choices {
		if c.Correct {
			m[c.ID] = true
		}
	}
	return m
}

func sameSet(a, b map[int64]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if !b[k] {
			return false
		}
	}
	return true
}

func (q *Question) IsCorrect(selected map[int64]bool) bool {
	return len(selected) > 0 && sameSet(selected, q.CorrectIDs())
}

type Exam struct {
	ID, UserID, CertID int64
	QuestionIDs        []int64
	Answers            map[string][]int64
	Started, Deadline  time.Time
	Finished           *time.Time
	Score              *int
	Cert               *Cert
}

type User struct {
	ID       int64
	Username string
	IsStaff  bool
	IsActive bool
	Created  time.Time
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func unix(t time.Time) int64 { return t.Unix() }

// ---- catalogue ----------------------------------------------------------

func (a *App) listCerts() ([]Cert, error) {
	rows, err := a.db.Query(`
		SELECT c.id, c.slug, c.name, c.code, c.exam_questions, c.exam_minutes, c.pass_percent,
		       (SELECT COUNT(*) FROM questions q JOIN domains d ON d.id = q.domain_id
		         WHERE d.cert_id = c.id AND q.active = 1)
		FROM certifications c ORDER BY c.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Cert
	for rows.Next() {
		var c Cert
		if err := rows.Scan(&c.ID, &c.Slug, &c.Name, &c.Code, &c.ExamQuestions, &c.ExamMinutes, &c.PassPercent, &c.Total); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (a *App) certBySlug(slug string) (*Cert, error) {
	var c Cert
	err := a.db.QueryRow(`SELECT id, slug, name, code, exam_questions, exam_minutes, pass_percent
		FROM certifications WHERE slug = ?`, slug).
		Scan(&c.ID, &c.Slug, &c.Name, &c.Code, &c.ExamQuestions, &c.ExamMinutes, &c.PassPercent)
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (a *App) certByID(id int64) (*Cert, error) {
	var c Cert
	err := a.db.QueryRow(`SELECT id, slug, name, code, exam_questions, exam_minutes, pass_percent
		FROM certifications WHERE id = ?`, id).
		Scan(&c.ID, &c.Slug, &c.Name, &c.Code, &c.ExamQuestions, &c.ExamMinutes, &c.PassPercent)
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (a *App) domains(certID int64) ([]Domain, error) {
	rows, err := a.db.Query(`SELECT id, cert_id, number, name, weight FROM domains
		WHERE cert_id = ? ORDER BY number`, certID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Domain
	for rows.Next() {
		var d Domain
		if err := rows.Scan(&d.ID, &d.CertID, &d.Number, &d.Name, &d.Weight); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// ---- questions ----------------------------------------------------------

const questionCols = `q.id, q.domain_id, q.task_id, q.key, q.text, q.explanation, q.source_url, q.reviewed, q.active`

type scanner interface{ Scan(...any) error }

func scanQuestion(s scanner) (*Question, error) {
	var q Question
	var rev, act int
	if err := s.Scan(&q.ID, &q.DomainID, &q.TaskID, &q.Key, &q.Text, &q.Expl, &q.SourceURL, &rev, &act); err != nil {
		return nil, err
	}
	q.Reviewed, q.Active = rev == 1, act == 1
	return &q, nil
}

// fill adds choices, tasks and domains to the questions.
func (a *App) fill(qs []*Question) error {
	if len(qs) == 0 {
		return nil
	}
	byID := map[int64]*Question{}
	ids := make([]any, 0, len(qs))
	marks := make([]string, 0, len(qs))
	for _, q := range qs {
		byID[q.ID] = q
		ids = append(ids, q.ID)
		marks = append(marks, "?")
	}
	rows, err := a.db.Query(`SELECT id, question_id, text, correct, why FROM choices
		WHERE question_id IN (`+strings.Join(marks, ",")+`) ORDER BY id`, ids...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var c Choice
		var correct int
		if err := rows.Scan(&c.ID, &c.QuestionID, &c.Text, &correct, &c.Why); err != nil {
			return err
		}
		c.Correct = correct == 1
		byID[c.QuestionID].Choices = append(byID[c.QuestionID].Choices, c)
	}
	if err := rows.Err(); err != nil {
		return err
	}

	tasks := map[int64]*Task{}
	trows, err := a.db.Query(`SELECT id, domain_id, code, title FROM tasks`)
	if err != nil {
		return err
	}
	defer trows.Close()
	for trows.Next() {
		var t Task
		if err := trows.Scan(&t.ID, &t.DomainID, &t.Code, &t.Title); err != nil {
			return err
		}
		tasks[t.ID] = &t
	}
	domains := map[int64]*Domain{}
	drows, err := a.db.Query(`SELECT id, cert_id, number, name, weight FROM domains`)
	if err != nil {
		return err
	}
	defer drows.Close()
	for drows.Next() {
		var d Domain
		if err := drows.Scan(&d.ID, &d.CertID, &d.Number, &d.Name, &d.Weight); err != nil {
			return err
		}
		domains[d.ID] = &d
	}
	for _, q := range qs {
		if q.TaskID.Valid {
			q.Task = tasks[q.TaskID.Int64]
		}
		q.Domain = domains[q.DomainID]
	}
	return nil
}

// activeQuestions are the active questions of a certification, optionally of one domain.
func (a *App) activeQuestions(certID int64, domainNumber int) ([]*Question, error) {
	query := `SELECT ` + questionCols + ` FROM questions q JOIN domains d ON d.id = q.domain_id
		WHERE d.cert_id = ? AND q.active = 1`
	args := []any{certID}
	if domainNumber > 0 {
		query += ` AND d.number = ?`
		args = append(args, domainNumber)
	}
	query += ` ORDER BY q.id`
	rows, err := a.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var qs []*Question
	for rows.Next() {
		q, err := scanQuestion(rows)
		if err != nil {
			return nil, err
		}
		qs = append(qs, q)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return qs, a.fill(qs)
}

func (a *App) questionsByIDs(ids []int64) (map[int64]*Question, error) {
	out := map[int64]*Question{}
	if len(ids) == 0 {
		return out, nil
	}
	args := make([]any, len(ids))
	marks := make([]string, len(ids))
	for i, id := range ids {
		args[i], marks[i] = id, "?"
	}
	rows, err := a.db.Query(`SELECT `+questionCols+` FROM questions q WHERE q.id IN (`+strings.Join(marks, ",")+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var qs []*Question
	for rows.Next() {
		q, err := scanQuestion(rows)
		if err != nil {
			return nil, err
		}
		qs = append(qs, q)
		out[q.ID] = q
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, a.fill(qs)
}

func (a *App) questionByID(id int64) (*Question, error) {
	m, err := a.questionsByIDs([]int64{id})
	if err != nil {
		return nil, err
	}
	q, ok := m[id]
	if !ok {
		return nil, sql.ErrNoRows
	}
	return q, nil
}

// lastResults gives, per question, whether the user's latest attempt was right.
func (a *App) lastResults(userID int64, qs []*Question) (map[int64]bool, error) {
	out := map[int64]bool{}
	if len(qs) == 0 {
		return out, nil
	}
	want := map[int64]bool{}
	for _, q := range qs {
		want[q.ID] = true
	}
	rows, err := a.db.Query(`SELECT question_id, correct FROM attempts WHERE user_id = ? ORDER BY id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var ok int
		if err := rows.Scan(&id, &ok); err != nil {
			return nil, err
		}
		if want[id] {
			out[id] = ok == 1
		}
	}
	return out, rows.Err()
}

func (a *App) recordAttempt(userID, questionID int64, correct bool) error {
	_, err := a.db.Exec(`INSERT INTO attempts (user_id, question_id, correct, created) VALUES (?, ?, ?, ?)`,
		userID, questionID, b2i(correct), time.Now().Unix())
	return err
}

// ---- exams --------------------------------------------------------------

const examCols = `id, user_id, cert_id, question_ids, answers, started, deadline, finished, score`

func scanExam(s scanner) (*Exam, error) {
	var e Exam
	var qids, answers string
	var started, deadline int64
	var finished, score sql.NullInt64
	if err := s.Scan(&e.ID, &e.UserID, &e.CertID, &qids, &answers, &started, &deadline, &finished, &score); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(qids), &e.QuestionIDs); err != nil {
		return nil, err
	}
	e.Answers = map[string][]int64{}
	if err := json.Unmarshal([]byte(answers), &e.Answers); err != nil {
		return nil, err
	}
	e.Started, e.Deadline = time.Unix(started, 0), time.Unix(deadline, 0)
	if finished.Valid {
		t := time.Unix(finished.Int64, 0)
		e.Finished = &t
	}
	if score.Valid {
		n := int(score.Int64)
		e.Score = &n
	}
	return &e, nil
}

func (a *App) examByID(id, userID int64) (*Exam, error) {
	e, err := scanExam(a.db.QueryRow(`SELECT `+examCols+` FROM exams WHERE id = ? AND user_id = ?`, id, userID))
	if err != nil {
		return nil, err
	}
	e.Cert, err = a.certByID(e.CertID)
	return e, err
}

func (a *App) recentExams(userID, certID int64, limit int) ([]*Exam, error) {
	rows, err := a.db.Query(`SELECT `+examCols+` FROM exams WHERE user_id = ? AND cert_id = ?
		ORDER BY id DESC LIMIT ?`, userID, certID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Exam
	for rows.Next() {
		e, err := scanExam(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (a *App) runningExam(userID, certID int64) (*Exam, error) {
	e, err := scanExam(a.db.QueryRow(`SELECT `+examCols+` FROM exams
		WHERE user_id = ? AND cert_id = ? AND finished IS NULL AND deadline > ?
		ORDER BY id LIMIT 1`, userID, certID, time.Now().Unix()))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return e, err
}

func (a *App) saveAnswers(e *Exam) error {
	b, _ := json.Marshal(e.Answers)
	_, err := a.db.Exec(`UPDATE exams SET answers = ? WHERE id = ?`, string(b), e.ID)
	return err
}
