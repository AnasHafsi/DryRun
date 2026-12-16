package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// importDjango copies people, answers, mock exams and question edits from the database of the
// Python version of DryRun. The file is opened read-only and is never changed. People who
// already exist here are skipped, so the command is safe to run twice. Passwords keep working:
// Django's hashes are read as they are and upgraded at the next login.
func (a *App) importDjango(path string) (string, error) {
	src, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return "", err
	}
	defer src.Close()
	if err := src.Ping(); err != nil {
		return "", err
	}
	var report strings.Builder
	tx, err := a.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()

	parse := func(s string) int64 {
		for _, layout := range []string{"2006-01-02 15:04:05.999999", "2006-01-02 15:04:05", time.RFC3339Nano} {
			if t, err := time.ParseInLocation(layout, s, time.UTC); err == nil {
				return t.Unix()
			}
		}
		return time.Now().Unix()
	}

	// people
	users := map[int64]int64{} // django id -> new id
	rows, err := src.Query(`SELECT id, username, password, is_staff, is_superuser, is_active, date_joined FROM auth_user`)
	if err != nil {
		return "", fmt.Errorf("not a DryRun database: %w", err)
	}
	type du struct {
		id                   int64
		name, hash, joined   string
		staff, super, active int
	}
	var list []du
	for rows.Next() {
		var u du
		if err := rows.Scan(&u.id, &u.name, &u.hash, &u.staff, &u.super, &u.active, &u.joined); err != nil {
			rows.Close()
			return "", err
		}
		list = append(list, u)
	}
	rows.Close()
	added, skipped := 0, 0
	for _, u := range list {
		var existing int64
		err := tx.QueryRow(`SELECT id FROM users WHERE username = ?`, u.name).Scan(&existing)
		if err == nil {
			users[u.id] = existing
			skipped++
			continue
		}
		res, err := tx.Exec(`INSERT INTO users (username, password_hash, is_staff, is_active, created) VALUES (?, ?, ?, ?, ?)`,
			u.name, u.hash, b2i(u.staff == 1 || u.super == 1), u.active, parse(u.joined))
		if err != nil {
			return "", err
		}
		users[u.id], _ = res.LastInsertId()
		added++
	}
	fmt.Fprintf(&report, "people: %d added, %d already here\n", added, skipped)

	// questions: match by key, then copy what was edited in the admin
	type dq struct {
		id                   int64
		key, text, expl, url string
		reviewed, active     int
	}
	qrows, err := src.Query(`SELECT id, key, text, explanation, source_url, reviewed, active FROM quiz_question ORDER BY id`)
	if err != nil {
		return "", err
	}
	var dqs []dq
	for qrows.Next() {
		var q dq
		if err := qrows.Scan(&q.id, &q.key, &q.text, &q.expl, &q.url, &q.reviewed, &q.active); err != nil {
			qrows.Close()
			return "", err
		}
		dqs = append(dqs, q)
	}
	qrows.Close()
	questions := map[int64]int64{}
	choices := map[int64]int64{}
	updated, missing := 0, 0
	for _, q := range dqs {
		var newID int64
		if err := tx.QueryRow(`SELECT id FROM questions WHERE key = ?`, q.key).Scan(&newID); err != nil {
			missing++
			continue
		}
		questions[q.id] = newID
		if _, err := tx.Exec(`UPDATE questions SET text = ?, explanation = ?, source_url = ?, reviewed = ?, active = ? WHERE id = ?`,
			q.text, q.expl, q.url, q.reviewed, q.active, newID); err != nil {
			return "", err
		}
		updated++
		type dc struct {
			id      int64
			text    string
			correct int
			why     string
		}
		crows, err := src.Query(`SELECT id, text, correct, why FROM quiz_choice WHERE question_id = ? ORDER BY id`, q.id)
		if err != nil {
			return "", err
		}
		var dcs []dc
		for crows.Next() {
			var c dc
			if err := crows.Scan(&c.id, &c.text, &c.correct, &c.why); err != nil {
				crows.Close()
				return "", err
			}
			dcs = append(dcs, c)
		}
		crows.Close()
		var mine []int64
		mrows, err := tx.Query(`SELECT id FROM choices WHERE question_id = ? ORDER BY id`, newID)
		if err != nil {
			return "", err
		}
		for mrows.Next() {
			var id int64
			mrows.Scan(&id)
			mine = append(mine, id)
		}
		mrows.Close()
		for i, c := range dcs {
			if i < len(mine) {
				_, err = tx.Exec(`UPDATE choices SET text = ?, correct = ?, why = ? WHERE id = ?`, c.text, c.correct, c.why, mine[i])
				choices[c.id] = mine[i]
			} else {
				var res sql.Result
				res, err = tx.Exec(`INSERT INTO choices (question_id, text, correct, why) VALUES (?, ?, ?, ?)`, newID, c.text, c.correct, c.why)
				if err == nil {
					choices[c.id], _ = res.LastInsertId()
				}
			}
			if err != nil {
				return "", err
			}
		}
		for _, id := range mine[min(len(mine), len(dcs)):] {
			if _, err := tx.Exec(`DELETE FROM choices WHERE id = ?`, id); err != nil {
				return "", err
			}
		}
	}
	fmt.Fprintf(&report, "questions: %d matched and copied, %d not in this version\n", updated, missing)

	// answers
	arows, err := src.Query(`SELECT user_id, question_id, correct, created FROM quiz_attempt ORDER BY id`)
	if err != nil {
		return "", err
	}
	n := 0
	for arows.Next() {
		var uid, qid int64
		var ok int
		var created string
		if err := arows.Scan(&uid, &qid, &ok, &created); err != nil {
			arows.Close()
			return "", err
		}
		nu, hasU := users[uid]
		nq, hasQ := questions[qid]
		if !hasU || !hasQ {
			continue
		}
		var dup int
		stamp := parse(created)
		tx.QueryRow(`SELECT COUNT(*) FROM attempts WHERE user_id = ? AND question_id = ? AND created = ? AND correct = ?`, nu, nq, stamp, ok).Scan(&dup)
		if dup > 0 {
			continue
		}
		if _, err := tx.Exec(`INSERT INTO attempts (user_id, question_id, correct, created) VALUES (?, ?, ?, ?)`, nu, nq, ok, stamp); err != nil {
			arows.Close()
			return "", err
		}
		n++
	}
	arows.Close()
	fmt.Fprintf(&report, "answers: %d copied\n", n)

	// mock exams
	erows, err := src.Query(`SELECT e.user_id, c.slug, e.question_ids, e.answers, e.started, e.deadline, e.finished, e.score
		FROM quiz_exam e JOIN quiz_certification c ON c.id = e.certification_id ORDER BY e.id`)
	if err != nil {
		return "", err
	}
	exams := 0
	for erows.Next() {
		var uid int64
		var slug, qids, answers, started, deadline string
		var finished sql.NullString
		var score sql.NullInt64
		if err := erows.Scan(&uid, &slug, &qids, &answers, &started, &deadline, &finished, &score); err != nil {
			erows.Close()
			return "", err
		}
		nu, ok := users[uid]
		if !ok {
			continue
		}
		var certID int64
		if tx.QueryRow(`SELECT id FROM certifications WHERE slug = ?`, slug).Scan(&certID) != nil {
			continue
		}
		var oldIDs []int64
		json.Unmarshal([]byte(qids), &oldIDs)
		var newIDs []int64
		for _, id := range oldIDs {
			if nid, ok := questions[id]; ok {
				newIDs = append(newIDs, nid)
			}
		}
		oldAnswers := map[string][]int64{}
		json.Unmarshal([]byte(answers), &oldAnswers)
		newAnswers := map[string][]int64{}
		for k, picks := range oldAnswers {
			qid, _ := parseInt(k)
			nq, ok := questions[qid]
			if !ok {
				continue
			}
			for _, p := range picks {
				if nc, ok := choices[p]; ok {
					newAnswers[itoa(nq)] = append(newAnswers[itoa(nq)], nc)
				}
			}
		}
		idsJSON, _ := json.Marshal(newIDs)
		ansJSON, _ := json.Marshal(newAnswers)
		var fin, sc any
		if finished.Valid {
			fin = parse(finished.String)
		}
		if score.Valid {
			sc = score.Int64
		}
		if _, err := tx.Exec(`INSERT INTO exams (user_id, cert_id, question_ids, answers, started, deadline, finished, score)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, nu, certID, string(idsJSON), string(ansJSON), parse(started), parse(deadline), fin, sc); err != nil {
			erows.Close()
			return "", err
		}
		exams++
	}
	erows.Close()
	fmt.Fprintf(&report, "mock exams: %d copied\n", exams)
	return report.String(), tx.Commit()
}
