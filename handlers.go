package main

import (
	"fmt"
	"math"
	"math/rand/v2"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

const roundSize = 5

// ---- sign in ------------------------------------------------------------

func (a *App) loginForm(w http.ResponseWriter, r *http.Request, c *Ctx) {
	if c.User != nil {
		c.redirect(w, r, "/")
		return
	}
	c.render(w, 200, "login.html", map[string]any{"Next": r.URL.Query().Get("next")})
}

func (a *App) loginSubmit(w http.ResponseWriter, r *http.Request, c *Ctx) {
	r.ParseForm()
	username, password := strings.TrimSpace(r.PostForm.Get("username")), r.PostForm.Get("password")
	next := r.PostForm.Get("next")
	ip := a.clientIP(r)
	if a.locked(ip, username) {
		w.Header().Set("Retry-After", "1800")
		c.render(w, http.StatusTooManyRequests, "locked.html", nil)
		return
	}
	user := a.authenticate(username, password)
	if user == nil {
		a.recordFailure(ip, username)
		if a.locked(ip, username) {
			w.Header().Set("Retry-After", "1800")
			c.render(w, http.StatusTooManyRequests, "locked.html", nil)
			return
		}
		c.render(w, 200, "login.html", map[string]any{"Failed": true, "Next": next})
		return
	}
	a.clearFailures(ip, username)
	c.Sess = a.login(w, c.Sess, user.ID)
	http.Redirect(w, r, safeNext(next), http.StatusSeeOther)
}

func (a *App) logoutSubmit(w http.ResponseWriter, r *http.Request, c *Ctx) {
	a.logout(w, c.Sess)
	http.Redirect(w, r, "/login/", http.StatusSeeOther)
}

func (a *App) passwordForm(w http.ResponseWriter, r *http.Request, c *Ctx) {
	c.render(w, 200, "password.html", nil)
}

func (a *App) passwordSubmit(w http.ResponseWriter, r *http.Request, c *Ctx) {
	r.ParseForm()
	old, one, two := r.PostForm.Get("old_password"), r.PostForm.Get("new_password1"), r.PostForm.Get("new_password2")
	errs := map[string]string{}
	var hash string
	a.db.QueryRow(`SELECT password_hash FROM users WHERE id = ?`, c.User.ID).Scan(&hash)
	if ok, _ := checkPassword(old, hash); !ok {
		errs["old"] = "Your old password was entered incorrectly. Please enter it again."
	}
	if msg := validatePassword(one, c.User.Username); msg != "" {
		errs["new1"] = msg
	}
	if one != two {
		errs["new2"] = "The two password fields didn't match."
	}
	if len(errs) > 0 {
		c.render(w, 200, "password.html", map[string]any{"Errors": errs})
		return
	}
	if err := a.setPassword(c.User.ID, one); err != nil {
		a.serverError(w, err)
		return
	}
	// other devices are signed out; this one gets a fresh session
	a.db.Exec(`DELETE FROM sessions WHERE user_id = ?`, c.User.ID)
	c.Sess = a.login(w, c.Sess, c.User.ID)
	http.Redirect(w, r, "/password/done/", http.StatusSeeOther)
}

func (a *App) passwordDone(w http.ResponseWriter, r *http.Request, c *Ctx) {
	c.render(w, 200, "password_done.html", nil)
}

// ---- progress -----------------------------------------------------------

type CertCard struct {
	Cert    Cert
	Known   int
	Percent int
}

func (a *App) home(w http.ResponseWriter, r *http.Request, c *Ctx) {
	certs, err := a.listCerts()
	if err != nil {
		a.serverError(w, err)
		return
	}
	var cards []CertCard
	for _, cert := range certs {
		card := CertCard{Cert: cert}
		qs, err := a.activeQuestions(cert.ID, 0)
		if err != nil {
			a.serverError(w, err)
			return
		}
		last, err := a.lastResults(c.User.ID, qs)
		if err != nil {
			a.serverError(w, err)
			return
		}
		for _, ok := range last {
			if ok {
				card.Known++
			}
		}
		if cert.Total > 0 {
			card.Percent = int(math.Round(100 * float64(card.Known) / float64(cert.Total)))
		}
		cards = append(cards, card)
	}
	c.render(w, 200, "home.html", map[string]any{"Cards": cards})
}

type DomainStat struct {
	Domain                          Domain
	Total, Seen, Known, Missed, New int
	Cells                           []string
	Label                           string
	Percent                         int
}

func (a *App) certification(w http.ResponseWriter, r *http.Request, c *Ctx) {
	cert, err := a.certBySlug(r.PathValue("slug"))
	if err != nil {
		a.fail(w, r, err)
		return
	}
	domains, err := a.domains(cert.ID)
	if err != nil {
		a.serverError(w, err)
		return
	}
	all, err := a.activeQuestions(cert.ID, 0)
	if err != nil {
		a.serverError(w, err)
		return
	}
	last, err := a.lastResults(c.User.ID, all)
	if err != nil {
		a.serverError(w, err)
		return
	}
	var stats []DomainStat
	missedTotal := 0
	for _, d := range domains {
		s := DomainStat{Domain: d}
		for _, q := range all {
			if q.DomainID != d.ID {
				continue
			}
			s.Total++
			if ok, seen := last[q.ID]; seen {
				s.Seen++
				if ok {
					s.Known++
				} else {
					s.Missed++
				}
			}
		}
		s.New = s.Total - s.Known - s.Missed
		for i := 0; i < s.Known; i++ {
			s.Cells = append(s.Cells, "right")
		}
		for i := 0; i < s.Missed; i++ {
			s.Cells = append(s.Cells, "missed")
		}
		for i := 0; i < s.New; i++ {
			s.Cells = append(s.Cells, "new")
		}
		s.Label = fmt.Sprintf("%d right, %d missed, %d not seen yet", s.Known, s.Missed, s.New)
		if s.Total > 0 {
			s.Percent = int(math.Round(100 * float64(s.Known) / float64(s.Total)))
		}
		missedTotal += s.Missed
		stats = append(stats, s)
	}
	exams, err := a.recentExams(c.User.ID, cert.ID, 5)
	if err != nil {
		a.serverError(w, err)
		return
	}
	c.render(w, 200, "certification.html", map[string]any{
		"Cert": cert, "Stats": stats, "Exams": exams, "Missed": missedTotal,
	})
}

type CoverageGroup struct {
	Domain Domain
	Tasks  []CoverageTask
}
type CoverageTask struct {
	Code, Title       string
	Total, Unreviewed int
}

// coverage is for staff: how many questions each exam guide topic has.
func (a *App) coverage(w http.ResponseWriter, r *http.Request, c *Ctx) {
	cert, err := a.certBySlug(r.PathValue("slug"))
	if err != nil {
		a.fail(w, r, err)
		return
	}
	domains, err := a.domains(cert.ID)
	if err != nil {
		a.serverError(w, err)
		return
	}
	rows, err := a.db.Query(`
		SELECT t.domain_id, t.code, t.title,
		  (SELECT COUNT(*) FROM questions q WHERE q.task_id = t.id AND q.active = 1),
		  (SELECT COUNT(*) FROM questions q WHERE q.task_id = t.id AND q.active = 1 AND q.reviewed = 0)
		FROM tasks t JOIN domains d ON d.id = t.domain_id
		WHERE d.cert_id = ? ORDER BY d.number, t.code`, cert.ID)
	if err != nil {
		a.serverError(w, err)
		return
	}
	defer rows.Close()
	byDomain := map[int64][]CoverageTask{}
	bank := 0
	for rows.Next() {
		var did int64
		var t CoverageTask
		if err := rows.Scan(&did, &t.Code, &t.Title, &t.Total, &t.Unreviewed); err != nil {
			a.serverError(w, err)
			return
		}
		byDomain[did] = append(byDomain[did], t)
		bank += t.Total
	}
	var groups []CoverageGroup
	for _, d := range domains {
		if len(byDomain[d.ID]) > 0 {
			groups = append(groups, CoverageGroup{d, byDomain[d.ID]})
		}
	}
	var untagged int
	a.db.QueryRow(`SELECT COUNT(*) FROM questions q JOIN domains d ON d.id = q.domain_id
		WHERE d.cert_id = ? AND q.active = 1 AND q.task_id IS NULL`, cert.ID).Scan(&untagged)
	c.render(w, 200, "coverage.html", map[string]any{"Cert": cert, "Groups": groups, "Untagged": untagged, "Bank": bank})
}

// ---- practice -----------------------------------------------------------

type RoundState struct {
	IDs     []int64         `json:"ids"`
	Results map[string]bool `json:"results"`
}

func roundSteps(st *RoundState, current, fresh int64) []string {
	steps := make([]string, 0, len(st.IDs))
	for _, id := range st.IDs {
		result, done := st.Results[itoa(id)]
		var step string
		switch {
		case !done && id == current:
			step = "current"
		case !done:
			step = "todo"
		case result:
			step = "right"
		default:
			step = "missed"
		}
		if id == fresh {
			step += " fresh"
		}
		steps = append(steps, step)
	}
	return steps
}

func roundKey(certID int64, domain int, mistakes bool) string {
	return fmt.Sprintf("round-%d-%d-%d", certID, domain, b2i(mistakes))
}

// practice shows one question. ?round=1 gives a short round, ?domain=N filters, ?mistakes=1 only missed ones.
func (a *App) practice(w http.ResponseWriter, r *http.Request, c *Ctx) {
	cert, err := a.certBySlug(r.PathValue("slug"))
	if err != nil {
		a.fail(w, r, err)
		return
	}
	query := r.URL.Query()
	number := atoi(query.Get("domain"))
	var domain *Domain
	if number > 0 {
		domains, err := a.domains(cert.ID)
		if err != nil {
			a.serverError(w, err)
			return
		}
		for i := range domains {
			if domains[i].Number == number {
				domain = &domains[i]
			}
		}
		if domain == nil {
			http.NotFound(w, r)
			return
		}
	}
	inRound := query.Get("round") == "1"
	mistakes := query.Get("mistakes") == "1"
	key := roundKey(cert.ID, number, mistakes)

	pool, err := a.activeQuestions(cert.ID, number)
	if err != nil {
		a.serverError(w, err)
		return
	}
	if mistakes {
		last, err := a.lastResults(c.User.ID, pool)
		if err != nil {
			a.serverError(w, err)
			return
		}
		var missed []*Question
		for _, q := range pool {
			if ok, seen := last[q.ID]; seen && !ok {
				missed = append(missed, q)
			}
		}
		pool = missed
	}

	data := map[string]any{"Cert": cert, "Domain": domain, "InRound": inRound, "Mistakes": mistakes}
	var question *Question

	if inRound {
		var state RoundState
		have := c.Sess.Get(key, &state)
		if !have || query.Get("new") == "1" {
			picked, err := a.pickQuestions(c.User.ID, pool, roundSize, nil)
			if err != nil {
				a.serverError(w, err)
				return
			}
			state = RoundState{Results: map[string]bool{}}
			for _, q := range picked {
				state.IDs = append(state.IDs, q.ID)
			}
			c.Sess.Set(key, state)
		}
		if state.Results == nil {
			state.Results = map[string]bool{}
		}
		var pending []int64
		for _, id := range state.IDs {
			if _, done := state.Results[itoa(id)]; !done {
				pending = append(pending, id)
			}
		}
		if len(pending) > 0 {
			if q, err := a.questionByID(pending[0]); err == nil && q.Active {
				question = q
			}
		}
		right := 0
		for _, ok := range state.Results {
			if ok {
				right++
			}
		}
		var current int64
		if question != nil {
			current = question.ID
		}
		data["Position"] = len(state.Results) + 1
		data["Steps"] = roundSteps(&state, current, 0)
		data["Size"] = len(state.IDs)
		data["Right"] = right
		data["Done"] = len(state.IDs) > 0 && question == nil
	} else {
		var recent []int64
		c.Sess.Get("recent", &recent)
		picked, err := a.pickQuestions(c.User.ID, pool, 1, recent)
		if err != nil {
			a.serverError(w, err)
			return
		}
		if len(picked) > 0 {
			question = picked[0]
		}
	}

	if question != nil {
		seed := rand.Int64N(1_000_000_000)
		data["Question"] = question
		data["Seed"] = seed
		data["Choices"] = shuffledChoices(question, seed)
		data["Multi"] = len(question.CorrectIDs())
	}
	w.Header().Set("Cache-Control", "no-store")
	page := "practice.html"
	if r.Header.Get("HX-Request") != "" {
		page = "_question.html"
	}
	c.render(w, 200, page, data)
}

func formIDs(values []string) []int64 {
	var out []int64
	for _, v := range values {
		if n := atoi(v); n != 0 {
			out = append(out, int64(n))
		}
	}
	return out
}

func (a *App) answer(w http.ResponseWriter, r *http.Request, c *Ctx) {
	question, err := a.questionByID(pathID(r, "id"))
	if err != nil || !question.Active {
		a.fail(w, r, errNotFound(err))
		return
	}
	r.ParseForm()
	valid := map[int64]bool{}
	for _, ch := range question.Choices {
		valid[ch.ID] = true
	}
	selected := idSet(formIDs(r.PostForm["choice"]))
	ok := len(selected) > 0
	for id := range selected {
		if !valid[id] {
			ok = false
		}
	}
	if !ok {
		http.Error(w, "Choose an answer first.", http.StatusBadRequest)
		return
	}
	correct := question.IsCorrect(selected)
	if err := a.recordAttempt(c.User.ID, question.ID, correct); err != nil {
		a.serverError(w, err)
		return
	}

	var recent []int64
	c.Sess.Get("recent", &recent)
	recent = append(recent, question.ID)
	if len(recent) > 10 {
		recent = recent[len(recent)-10:]
	}
	c.Sess.Set("recent", recent)

	cert, err := a.certByID(question.Domain.CertID)
	if err != nil {
		a.serverError(w, err)
		return
	}
	domainNumber := atoi(r.PostForm.Get("domain"))
	inRound := r.PostForm.Get("round") == "1"
	mistakes := r.PostForm.Get("mistakes") == "1"
	key := roundKey(cert.ID, domainNumber, mistakes)
	var state RoundState
	haveState := c.Sess.Get(key, &state)
	if state.Results == nil {
		state.Results = map[string]bool{}
	}
	var steps []string
	if inRound && haveState {
		for _, id := range state.IDs {
			if id == question.ID {
				if _, done := state.Results[itoa(id)]; !done {
					state.Results[itoa(id)] = correct
				}
				c.Sess.Set(key, state)
				break
			}
		}
		steps = roundSteps(&state, 0, question.ID)
	}

	next := url.Values{}
	if inRound {
		next.Set("round", "1")
	}
	if domainNumber > 0 {
		next.Set("domain", itoa(int64(domainNumber)))
	}
	if mistakes {
		next.Set("mistakes", "1")
	}
	c.render(w, 200, "_feedback.html", map[string]any{
		"Steps": steps, "Cert": cert, "Question": question,
		"Choices":  shuffledChoices(question, int64(atoi(r.PostForm.Get("seed")))),
		"Selected": selected, "Correct": correct, "NextQS": next.Encode(),
	})
}

// ---- mock exams ---------------------------------------------------------

func (a *App) examStart(w http.ResponseWriter, r *http.Request, c *Ctx) {
	cert, err := a.certBySlug(r.PathValue("slug"))
	if err != nil {
		a.fail(w, r, err)
		return
	}
	exam, err := a.runningExam(c.User.ID, cert.ID)
	if err == nil && exam == nil {
		exam, err = a.startExam(c.User.ID, cert)
	}
	if err != nil {
		a.serverError(w, err)
		return
	}
	c.redirect(w, r, fmt.Sprintf("/exam/%d/", exam.ID))
}

func clamp(n, lo, hi int) int { return min(max(n, lo), hi) }

func (a *App) examQuestion(w http.ResponseWriter, r *http.Request, c *Ctx) {
	exam, err := a.examByID(pathID(r, "id"), c.User.ID)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	if exam.Finished == nil && (!time.Now().Before(exam.Deadline) || len(exam.QuestionIDs) == 0) {
		if exam, err = a.finishExam(exam); err != nil {
			a.serverError(w, err)
			return
		}
	}
	if exam.Finished != nil {
		c.redirect(w, r, fmt.Sprintf("/exam/%d/result/", exam.ID))
		return
	}
	total := len(exam.QuestionIDs)
	n := clamp(atoiDefault(r.URL.Query().Get("n"), 1), 1, total)
	question, err := a.questionByID(exam.QuestionIDs[n-1])
	if err != nil {
		a.fail(w, r, err)
		return
	}
	base := fmt.Sprintf("/exam/%d/", exam.ID)
	if r.Method == http.MethodPost {
		r.ParseForm()
		valid := map[int64]bool{}
		for _, ch := range question.Choices {
			valid[ch.ID] = true
		}
		var selected []int64
		for _, id := range formIDs(r.PostForm["choice"]) {
			if valid[id] {
				selected = append(selected, id)
			}
		}
		if len(selected) > 0 {
			exam.Answers[itoa(question.ID)] = selected
		} else {
			delete(exam.Answers, itoa(question.ID))
		}
		if err := a.saveAnswers(exam); err != nil {
			a.serverError(w, err)
			return
		}
		goTo := clamp(atoiDefault(r.PostForm.Get("goto"), n), 0, total)
		if goTo == 0 {
			c.redirect(w, r, fmt.Sprintf("%s?n=%d#overview", base, n))
			return
		}
		c.redirect(w, r, fmt.Sprintf("%s?n=%d", base, goTo))
		return
	}

	type cell struct {
		I    int
		Done bool
	}
	var grid []cell
	for i, id := range exam.QuestionIDs {
		_, done := exam.Answers[itoa(id)]
		grid = append(grid, cell{i + 1, done})
	}
	w.Header().Set("Cache-Control", "no-store")
	c.render(w, 200, "exam.html", map[string]any{
		"Exam": exam, "Question": question,
		"Choices":  shuffledChoices(question, exam.ID),
		"Selected": idSet(exam.Answers[itoa(question.ID)]),
		"Multi":    len(question.CorrectIDs()),
		"N":        n, "Total": total, "Grid": grid, "Answered": len(exam.Answers),
		"SecondsLeft": int(time.Until(exam.Deadline).Seconds()),
	})
}

func (a *App) examFinish(w http.ResponseWriter, r *http.Request, c *Ctx) {
	exam, err := a.examByID(pathID(r, "id"), c.User.ID)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	if _, err := a.finishExam(exam); err != nil {
		a.serverError(w, err)
		return
	}
	c.redirect(w, r, fmt.Sprintf("/exam/%d/result/", exam.ID))
}

type ResultRow struct {
	Question *Question
	OK       bool
	Skipped  bool
	Selected map[int64]bool
	Choices  []Choice
}

type DomainResult struct {
	Domain       *Domain
	Right, Total int
	Cells        []string
}

func (a *App) examResult(w http.ResponseWriter, r *http.Request, c *Ctx) {
	exam, err := a.examByID(pathID(r, "id"), c.User.ID)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	if exam.Finished == nil {
		c.redirect(w, r, fmt.Sprintf("/exam/%d/", exam.ID))
		return
	}
	qs, err := a.questionsByIDs(exam.QuestionIDs)
	if err != nil {
		a.serverError(w, err)
		return
	}
	var missedRows, rightRows []ResultRow
	domains := map[int]*DomainResult{}
	for _, id := range exam.QuestionIDs {
		q := qs[id]
		if q == nil {
			continue
		}
		sel := idSet(exam.Answers[itoa(q.ID)])
		ok := q.IsCorrect(sel)
		row := ResultRow{q, ok, len(sel) == 0, sel, shuffledChoices(q, exam.ID)}
		if ok {
			rightRows = append(rightRows, row)
		} else {
			missedRows = append(missedRows, row)
		}
		d := domains[q.Domain.Number]
		if d == nil {
			d = &DomainResult{Domain: q.Domain}
			domains[q.Domain.Number] = d
		}
		d.Total++
		switch {
		case ok:
			d.Right++
			d.Cells = append(d.Cells, "right")
		case len(sel) > 0:
			d.Cells = append(d.Cells, "missed")
		default:
			d.Cells = append(d.Cells, "skipped")
		}
	}
	var numbers []int
	for n := range domains {
		numbers = append(numbers, n)
	}
	sort.Ints(numbers)
	var byDomain []*DomainResult
	for _, n := range numbers {
		byDomain = append(byDomain, domains[n])
	}
	total := len(exam.QuestionIDs)
	score := 0
	if exam.Score != nil {
		score = *exam.Score
	}
	percent := 0
	if total > 0 {
		percent = int(math.Round(100 * float64(score) / float64(total)))
	}
	c.render(w, 200, "result.html", map[string]any{
		"Exam": exam, "Score": score, "MissedRows": missedRows, "RightRows": rightRows,
		"Domains": byDomain, "Total": total, "Percent": percent,
		"Passed": percent >= exam.Cert.PassPercent,
	})
}
