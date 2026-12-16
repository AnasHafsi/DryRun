package main

import (
	"encoding/json"
	"hash/fnv"
	"math/rand/v2"
	"time"
)

// shuffledChoices gives a stable order for a seed, so the feedback matches what the person saw.
func shuffledChoices(q *Question, seed int64) []Choice {
	out := append([]Choice(nil), q.Choices...)
	h := fnv.New64a()
	h.Write([]byte{byte(seed), byte(seed >> 8), byte(seed >> 16), byte(seed >> 24), byte(seed >> 32),
		byte(q.ID), byte(q.ID >> 8), byte(q.ID >> 16), byte(q.ID >> 24)})
	r := rand.New(rand.NewPCG(h.Sum64(), uint64(seed)))
	r.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	return out
}

// pickQuestions chooses `count` questions at random. Missed ones are likelier than unseen
// ones, and those likelier than ones already known.
func (a *App) pickQuestions(userID int64, questions []*Question, count int, exclude []int64) ([]*Question, error) {
	skip := map[int64]bool{}
	for _, id := range exclude {
		skip[id] = true
	}
	var pool []*Question
	for _, q := range questions {
		if !skip[q.ID] {
			pool = append(pool, q)
		}
	}
	if len(pool) == 0 {
		pool = append(pool, questions...)
	}
	last, err := a.lastResults(userID, pool)
	if err != nil {
		return nil, err
	}
	weight := func(q *Question) int {
		ok, seen := last[q.ID]
		switch {
		case !seen:
			return 4
		case ok:
			return 1
		default:
			return 6
		}
	}
	var picked []*Question
	for len(pool) > 0 && len(picked) < count {
		total := 0
		for _, q := range pool {
			total += weight(q)
		}
		n := rand.IntN(total)
		for i, q := range pool {
			n -= weight(q)
			if n < 0 {
				picked = append(picked, q)
				pool = append(pool[:i], pool[i+1:]...)
				break
			}
		}
	}
	return picked, nil
}

// examQuotas splits `total` across domains by weight, never more than a domain has.
func examQuotas(domains []Domain, available map[int64]int, total int) map[int64]int {
	sum := 0
	for _, n := range available {
		sum += n
	}
	if total > sum {
		total = sum
	}
	quotas := map[int64]int{}
	for _, d := range domains {
		quotas[d.ID] = 0
	}
	for i := 0; i < total; i++ {
		var best *Domain
		var bestScore float64
		for j := range domains {
			d := &domains[j]
			if quotas[d.ID] >= available[d.ID] {
				continue
			}
			w := d.Weight
			if w < 1 {
				w = 1
			}
			// the next slot goes to the domain furthest below its weighted share
			score := float64(quotas[d.ID]+1) / float64(w)
			if best == nil || score < bestScore {
				best, bestScore = d, score
			}
		}
		quotas[best.ID]++
	}
	return quotas
}

func (a *App) startExam(userID int64, cert *Cert) (*Exam, error) {
	domains, err := a.domains(cert.ID)
	if err != nil {
		return nil, err
	}
	all, err := a.activeQuestions(cert.ID, 0)
	if err != nil {
		return nil, err
	}
	byDomain := map[int64][]*Question{}
	available := map[int64]int{}
	for _, q := range all {
		byDomain[q.DomainID] = append(byDomain[q.DomainID], q)
		available[q.DomainID]++
	}
	quotas := examQuotas(domains, available, cert.ExamQuestions)
	var ids []int64
	for _, d := range domains {
		qs := byDomain[d.ID]
		rand.Shuffle(len(qs), func(i, j int) { qs[i], qs[j] = qs[j], qs[i] })
		for _, q := range qs[:quotas[d.ID]] {
			ids = append(ids, q.ID)
		}
	}
	rand.Shuffle(len(ids), func(i, j int) { ids[i], ids[j] = ids[j], ids[i] })
	// keep the real exam's time per question when the bank is still small
	minutes := int(float64(cert.ExamMinutes)*float64(len(ids))/float64(cert.ExamQuestions) + 0.5)
	if minutes < 1 {
		minutes = 1
	}
	now := time.Now()
	idsJSON, _ := json.Marshal(ids)
	res, err := a.db.Exec(`INSERT INTO exams (user_id, cert_id, question_ids, answers, started, deadline)
		VALUES (?, ?, ?, '{}', ?, ?)`, userID, cert.ID, string(idsJSON), now.Unix(), now.Add(time.Duration(minutes)*time.Minute).Unix())
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return a.examByID(id, userID)
}

// finishExam grades an exam once. Calling it again returns the stored result.
func (a *App) finishExam(e *Exam) (*Exam, error) {
	if e.Finished != nil {
		return e, nil
	}
	qs, err := a.questionsByIDs(e.QuestionIDs)
	if err != nil {
		return nil, err
	}
	score := 0
	type attempt struct {
		qid     int64
		correct bool
	}
	var attempts []attempt
	for _, id := range e.QuestionIDs {
		q := qs[id]
		if q == nil {
			continue
		}
		sel := idSet(e.Answers[itoa(q.ID)])
		if len(sel) == 0 {
			continue
		}
		ok := q.IsCorrect(sel)
		if ok {
			score++
		}
		attempts = append(attempts, attempt{q.ID, ok})
	}
	tx, err := a.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	res, err := tx.Exec(`UPDATE exams SET finished = ?, score = ? WHERE id = ? AND finished IS NULL`, now, score, e.ID)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		for _, at := range attempts {
			if _, err := tx.Exec(`INSERT INTO attempts (user_id, question_id, correct, created) VALUES (?, ?, ?, ?)`,
				e.UserID, at.qid, b2i(at.correct), now); err != nil {
				return nil, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return a.examByID(e.ID, e.UserID)
}

func idSet(ids []int64) map[int64]bool {
	m := make(map[int64]bool, len(ids))
	for _, id := range ids {
		m[id] = true
	}
	return m
}
