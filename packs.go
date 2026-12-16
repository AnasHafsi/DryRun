package main

import (
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
)

//go:embed packs
var embeddedPacks embed.FS

type packFile struct {
	Name          string `json:"name"`
	Code          string `json:"code"`
	ExamQuestions int    `json:"exam_questions"`
	ExamMinutes   int    `json:"exam_minutes"`
	PassPercent   int    `json:"pass_percent"`
	Domains       []struct {
		Number int    `json:"number"`
		Name   string `json:"name"`
		Weight int    `json:"weight"`
	} `json:"domains"`
	Tasks []struct {
		Code  string `json:"code"`
		Title string `json:"title"`
	} `json:"tasks"`
}

type packQuestion struct {
	Key         string `json:"key"`
	Domain      int    `json:"domain"`
	Task        string `json:"task"`
	Text        string `json:"text"`
	Explanation string `json:"explanation"`
	Source      string `json:"source"`
	Choices     []struct {
		Text    string `json:"text"`
		Correct bool   `json:"correct"`
		Why     string `json:"why"`
	} `json:"choices"`
}

// importPacks loads question packs. New questions are added; existing ones are left alone
// so edits made in the admin survive. With update=true they are overwritten from the files.
// Packs come from the binary, plus any folder in PACKS_DIR.
func (a *App) importPacks(update bool) (string, error) {
	sources := []fs.FS{}
	embedded, _ := fs.Sub(embeddedPacks, "packs")
	sources = append(sources, embedded)
	if dir := os.Getenv("PACKS_DIR"); dir != "" {
		sources = append(sources, os.DirFS(dir))
	}
	var report strings.Builder
	seen := map[string]bool{}
	for _, src := range sources {
		entries, err := fs.ReadDir(src, ".")
		if err != nil {
			return report.String(), err
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			added, changed, err := a.importPack(src, e.Name(), update)
			if err != nil {
				return report.String(), fmt.Errorf("%s: %w", e.Name(), err)
			}
			if seen[e.Name()] {
				continue
			}
			seen[e.Name()] = true
			fmt.Fprintf(&report, "%s: %d added, %d updated\n", e.Name(), added, changed)
		}
	}
	return report.String(), nil
}

func (a *App) importPack(src fs.FS, slug string, update bool) (added, changed int, err error) {
	var pack packFile
	var questions []packQuestion
	if err := readJSON(src, path.Join(slug, "pack.json"), &pack); err != nil {
		return 0, 0, err
	}
	if err := readJSON(src, path.Join(slug, "questions.json"), &questions); err != nil {
		return 0, 0, err
	}
	tx, err := a.db.Begin()
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`INSERT INTO certifications (slug, name, code, exam_questions, exam_minutes, pass_percent)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(slug) DO UPDATE SET name = excluded.name, code = excluded.code,
		  exam_questions = excluded.exam_questions, exam_minutes = excluded.exam_minutes,
		  pass_percent = excluded.pass_percent`,
		slug, pack.Name, pack.Code, pack.ExamQuestions, pack.ExamMinutes, pack.PassPercent); err != nil {
		return 0, 0, err
	}
	var certID int64
	if err := tx.QueryRow(`SELECT id FROM certifications WHERE slug = ?`, slug).Scan(&certID); err != nil {
		return 0, 0, err
	}
	domains := map[int]int64{}
	for _, d := range pack.Domains {
		if _, err := tx.Exec(`INSERT INTO domains (cert_id, number, name, weight) VALUES (?, ?, ?, ?)
			ON CONFLICT(cert_id, number) DO UPDATE SET name = excluded.name, weight = excluded.weight`,
			certID, d.Number, d.Name, d.Weight); err != nil {
			return 0, 0, err
		}
		var id int64
		if err := tx.QueryRow(`SELECT id FROM domains WHERE cert_id = ? AND number = ?`, certID, d.Number).Scan(&id); err != nil {
			return 0, 0, err
		}
		domains[d.Number] = id
	}
	tasks := map[string]int64{}
	taskDomain := map[string]int64{}
	for _, t := range pack.Tasks {
		number, _ := strconv.Atoi(strings.SplitN(t.Code, ".", 2)[0])
		did, ok := domains[number]
		if !ok {
			return 0, 0, fmt.Errorf("task %s: unknown domain", t.Code)
		}
		if _, err := tx.Exec(`INSERT INTO tasks (domain_id, code, title) VALUES (?, ?, ?)
			ON CONFLICT(domain_id, code) DO UPDATE SET title = excluded.title`, did, t.Code, t.Title); err != nil {
			return 0, 0, err
		}
		var id int64
		if err := tx.QueryRow(`SELECT id FROM tasks WHERE domain_id = ? AND code = ?`, did, t.Code).Scan(&id); err != nil {
			return 0, 0, err
		}
		tasks[t.Code], taskDomain[t.Code] = id, did
	}

	for _, item := range questions {
		right := 0
		for _, c := range item.Choices {
			if c.Correct {
				right++
			}
		}
		if len(item.Choices) < 4 || right == 0 || right == len(item.Choices) {
			return 0, 0, fmt.Errorf("%s: need 4+ choices with some right and some wrong", item.Key)
		}
		did, ok := domains[item.Domain]
		if !ok {
			return 0, 0, fmt.Errorf("%s: unknown domain %d", item.Key, item.Domain)
		}
		var taskID sql.NullInt64
		if item.Task != "" {
			tid, ok := tasks[item.Task]
			if !ok {
				return 0, 0, fmt.Errorf("%s: unknown task %s", item.Key, item.Task)
			}
			if taskDomain[item.Task] != did {
				return 0, 0, fmt.Errorf("%s: task %s is not in domain %d", item.Key, item.Task, item.Domain)
			}
			taskID = sql.NullInt64{Int64: tid, Valid: true}
		}
		var qid int64
		var existingTask sql.NullInt64
		err := tx.QueryRow(`SELECT id, task_id FROM questions WHERE key = ?`, item.Key).Scan(&qid, &existingTask)
		exists := err == nil
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return 0, 0, err
		}
		if exists && !update {
			if taskID.Valid && !existingTask.Valid { // fill in only, never overwrite edits
				if _, err := tx.Exec(`UPDATE questions SET task_id = ? WHERE id = ?`, taskID, qid); err != nil {
					return 0, 0, err
				}
			}
			continue
		}
		if exists {
			changed++
			if _, err := tx.Exec(`UPDATE questions SET domain_id = ?, task_id = ?, text = ?, explanation = ?,
				source_url = ?, reviewed = 0 WHERE id = ?`,
				did, taskID, item.Text, item.Explanation, item.Source, qid); err != nil {
				return 0, 0, err
			}
		} else {
			added++
			res, err := tx.Exec(`INSERT INTO questions (domain_id, task_id, key, text, explanation, source_url)
				VALUES (?, ?, ?, ?, ?, ?)`, did, taskID, item.Key, item.Text, item.Explanation, item.Source)
			if err != nil {
				return 0, 0, err
			}
			qid, _ = res.LastInsertId()
		}
		// keep choice ids stable where possible, past exams refer to them
		rows, err := tx.Query(`SELECT id FROM choices WHERE question_id = ? ORDER BY id`, qid)
		if err != nil {
			return 0, 0, err
		}
		var existing []int64
		for rows.Next() {
			var id int64
			rows.Scan(&id)
			existing = append(existing, id)
		}
		rows.Close()
		for i, c := range item.Choices {
			if i < len(existing) {
				_, err = tx.Exec(`UPDATE choices SET text = ?, correct = ?, why = ? WHERE id = ?`,
					c.Text, b2i(c.Correct), c.Why, existing[i])
			} else {
				_, err = tx.Exec(`INSERT INTO choices (question_id, text, correct, why) VALUES (?, ?, ?, ?)`,
					qid, c.Text, b2i(c.Correct), c.Why)
			}
			if err != nil {
				return 0, 0, err
			}
		}
		for _, id := range existing[min(len(existing), len(item.Choices)):] {
			if _, err := tx.Exec(`DELETE FROM choices WHERE id = ?`, id); err != nil {
				return 0, 0, err
			}
		}
	}
	return added, changed, tx.Commit()
}

func readJSON(src fs.FS, name string, into any) error {
	b, err := fs.ReadFile(src, name)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, into)
}
