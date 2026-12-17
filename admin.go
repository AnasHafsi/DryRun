package main

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

func (a *App) adminRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /admin/{$}", a.staff(a.adminIndex))
	m.HandleFunc("GET /admin/users/{$}", a.staff(a.adminUsers))
	m.HandleFunc("POST /admin/users/{$}", a.staff(a.adminUserAdd))
	m.HandleFunc("POST /admin/users/{id}/{$}", a.staff(a.adminUserChange))
	m.HandleFunc("GET /admin/questions/{$}", a.staff(a.adminQuestions))
	m.HandleFunc("POST /admin/questions/{$}", a.staff(a.adminQuestionsBulk))
	m.HandleFunc("GET /admin/questions/new/{$}", a.staff(a.adminQuestionForm))
	m.HandleFunc("POST /admin/questions/new/{$}", a.staff(a.adminQuestionSave))
	m.HandleFunc("GET /admin/questions/{id}/{$}", a.staff(a.adminQuestionForm))
	m.HandleFunc("POST /admin/questions/{id}/{$}", a.staff(a.adminQuestionSave))
}

func (a *App) adminIndex(w http.ResponseWriter, r *http.Request, c *Ctx) {
	var users, questions, unreviewed int
	a.db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&users)
	a.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(reviewed = 0), 0) FROM questions`).Scan(&questions, &unreviewed)
	c.render(w, 200, "admin_index.html", map[string]any{"Users": users, "Questions": questions, "Unreviewed": unreviewed})
}

// ---- users --------------------------------------------------------------

type UserRow struct {
	User
	Answers int
	Last    *time.Time
}

func (a *App) userRows() ([]UserRow, error) {
	rows, err := a.db.Query(`
		SELECT u.id, u.username, u.is_staff, u.is_active, u.created,
		       (SELECT COUNT(*) FROM attempts t WHERE t.user_id = u.id),
		       (SELECT MAX(created) FROM attempts t WHERE t.user_id = u.id)
		FROM users u ORDER BY u.username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UserRow
	for rows.Next() {
		var u UserRow
		var staff, active int
		var created int64
		var last sql.NullInt64
		if err := rows.Scan(&u.ID, &u.Username, &staff, &active, &created, &u.Answers, &last); err != nil {
			return nil, err
		}
		u.IsStaff, u.IsActive, u.Created = staff == 1, active == 1, time.Unix(created, 0)
		if last.Valid {
			t := time.Unix(last.Int64, 0)
			u.Last = &t
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (a *App) renderUsers(w http.ResponseWriter, c *Ctx, extra map[string]any) {
	users, err := a.userRows()
	if err != nil {
		a.serverError(w, err)
		return
	}
	data := map[string]any{"People": users}
	for k, v := range extra {
		data[k] = v
	}
	c.render(w, 200, "admin_users.html", data)
}

func (a *App) adminUsers(w http.ResponseWriter, r *http.Request, c *Ctx) {
	a.renderUsers(w, c, nil)
}

func (a *App) adminUserAdd(w http.ResponseWriter, r *http.Request, c *Ctx) {
	r.ParseForm()
	name, password := strings.TrimSpace(r.PostForm.Get("username")), r.PostForm.Get("password")
	generated := password == ""
	if generated {
		password = randomPassword()
	}
	if _, err := a.createUser(name, password, r.PostForm.Get("staff") == "1"); err != nil {
		a.renderUsers(w, c, map[string]any{"Error": capitalise(err.Error()), "FormName": name})
		return
	}
	extra := map[string]any{"Notice": fmt.Sprintf("Added %s.", name)}
	if generated {
		extra["Notice"] = fmt.Sprintf("Added %s. Their password is shown once:", name)
		extra["Secret"] = password
	}
	a.renderUsers(w, c, extra)
}

func (a *App) adminUserChange(w http.ResponseWriter, r *http.Request, c *Ctx) {
	r.ParseForm()
	target, err := a.userByID(pathID(r, "id"))
	if err != nil {
		a.fail(w, r, err)
		return
	}
	fail := func(msg string) { a.renderUsers(w, c, map[string]any{"Error": msg}) }
	admins := 0
	a.db.QueryRow(`SELECT COUNT(*) FROM users WHERE is_staff = 1 AND is_active = 1`).Scan(&admins)
	lastAdmin := target.IsStaff && target.IsActive && admins <= 1

	switch r.PostForm.Get("action") {
	case "password":
		password := r.PostForm.Get("password")
		generated := password == ""
		if generated {
			password = randomPassword()
		}
		if msg := validatePassword(password, target.Username); msg != "" {
			fail(msg)
			return
		}
		if err := a.setPassword(target.ID, password); err != nil {
			a.serverError(w, err)
			return
		}
		a.db.Exec(`DELETE FROM sessions WHERE user_id = ?`, target.ID)
		extra := map[string]any{"Notice": fmt.Sprintf("Changed the password for %s. They are signed out everywhere.", target.Username)}
		if generated {
			extra["Notice"] = fmt.Sprintf("New password for %s, shown once:", target.Username)
			extra["Secret"] = password
		}
		a.renderUsers(w, c, extra)
	case "staff":
		if lastAdmin {
			fail("There must be at least one active admin.")
			return
		}
		a.db.Exec(`UPDATE users SET is_staff = ? WHERE id = ?`, b2i(!target.IsStaff), target.ID)
		a.renderUsers(w, c, map[string]any{"Notice": fmt.Sprintf("Updated %s.", target.Username)})
	case "active":
		if lastAdmin {
			fail("There must be at least one active admin.")
			return
		}
		a.db.Exec(`UPDATE users SET is_active = ? WHERE id = ?`, b2i(!target.IsActive), target.ID)
		if target.IsActive {
			a.db.Exec(`DELETE FROM sessions WHERE user_id = ?`, target.ID)
		}
		a.renderUsers(w, c, map[string]any{"Notice": fmt.Sprintf("Updated %s.", target.Username)})
	case "delete":
		if target.ID == c.User.ID || lastAdmin {
			fail("You can't delete yourself or the last admin.")
			return
		}
		if _, err := a.db.Exec(`DELETE FROM users WHERE id = ?`, target.ID); err != nil {
			a.serverError(w, err)
			return
		}
		a.renderUsers(w, c, map[string]any{"Notice": fmt.Sprintf("Deleted %s and their answers.", target.Username)})
	default:
		http.Error(w, "Unknown action.", http.StatusBadRequest)
	}
}

func capitalise(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// ---- questions ----------------------------------------------------------

const questionsPerPage = 40

type QuestionRow struct {
	ID               int64
	Text             string
	Reviewed, Active bool
	Task             string
	Domain           int
	Cert             string
}

type option struct {
	ID    int64
	Label string
}

func (a *App) options(query string) ([]option, error) {
	rows, err := a.db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []option
	for rows.Next() {
		var o option
		if err := rows.Scan(&o.ID, &o.Label); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func (a *App) taskOptions() ([]option, error) {
	return a.options(`SELECT t.id, c.code || ' ' || t.code || ' ' || t.title FROM tasks t JOIN domains d ON d.id = t.domain_id
		JOIN certifications c ON c.id = d.cert_id ORDER BY c.name, d.number, t.code`)
}

func (a *App) domainOptions() ([]option, error) {
	return a.options(`SELECT d.id, c.code || ' ' || d.number || '. ' || d.name FROM domains d
		JOIN certifications c ON c.id = d.cert_id ORDER BY c.name, d.number`)
}

func (a *App) adminQuestions(w http.ResponseWriter, r *http.Request, c *Ctx) {
	q := r.URL.Query()
	where, args := []string{"1=1"}, []any{}
	switch q.Get("reviewed") {
	case "yes":
		where = append(where, "q.reviewed = 1")
	case "no":
		where = append(where, "q.reviewed = 0")
	}
	switch q.Get("active") {
	case "yes":
		where = append(where, "q.active = 1")
	case "no":
		where = append(where, "q.active = 0")
	}
	if id := atoi(q.Get("cert")); id > 0 {
		where, args = append(where, "q.domain_id IN (SELECT id FROM domains WHERE cert_id = ?)"), append(args, id)
	}
	if id := atoi(q.Get("domain")); id > 0 {
		where, args = append(where, "q.domain_id = ?"), append(args, id)
	}
	if id := atoi(q.Get("task")); id > 0 {
		where, args = append(where, "q.task_id = ?"), append(args, id)
	}
	if text := strings.TrimSpace(q.Get("q")); text != "" {
		like := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(text) + "%"
		where = append(where, `(q.text LIKE ? ESCAPE '\' OR q.key LIKE ? ESCAPE '\')`)
		args = append(args, like, like)
	}
	clause := strings.Join(where, " AND ")
	var total int
	a.db.QueryRow(`SELECT COUNT(*) FROM questions q WHERE `+clause, args...).Scan(&total)
	pages := max((total+questionsPerPage-1)/questionsPerPage, 1)
	page := min(max(atoiDefault(q.Get("page"), 1), 1), pages)
	rows, err := a.db.Query(`SELECT q.id, q.text, q.reviewed, q.active, COALESCE(t.code, ''), d.number, c.code
		FROM questions q JOIN domains d ON d.id = q.domain_id JOIN certifications c ON c.id = d.cert_id LEFT JOIN tasks t ON t.id = q.task_id
		WHERE `+clause+` ORDER BY q.id LIMIT ? OFFSET ?`,
		append(args, questionsPerPage, (page-1)*questionsPerPage)...)
	if err != nil {
		a.serverError(w, err)
		return
	}
	defer rows.Close()
	var list []QuestionRow
	for rows.Next() {
		var row QuestionRow
		var rev, act int
		if err := rows.Scan(&row.ID, &row.Text, &rev, &act, &row.Task, &row.Domain, &row.Cert); err != nil {
			a.serverError(w, err)
			return
		}
		row.Reviewed, row.Active = rev == 1, act == 1
		list = append(list, row)
	}
	domains, _ := a.domainOptions()
	tasks, _ := a.taskOptions()
	certs, _ := a.options(`SELECT id, code || ' ' || name FROM certifications ORDER BY name`)
	link := func(page int) string {
		v := url.Values{}
		for k, vals := range q {
			if k != "page" && k != "done" && len(vals) > 0 && vals[0] != "" {
				v.Set(k, vals[0])
			}
		}
		if page > 1 {
			v.Set("page", fmt.Sprint(page))
		}
		if len(v) == 0 {
			return "/admin/questions/"
		}
		return "/admin/questions/?" + v.Encode()
	}
	c.render(w, 200, "admin_questions.html", map[string]any{
		"Rows": list, "Total": total, "Page": page, "Pages": pages,
		"PrevURL": link(page - 1), "NextURL": link(page + 1), "Here": link(page),
		"Domains": domains, "Tasks": tasks, "Certs": certs,
		"F": map[string]string{"reviewed": q.Get("reviewed"), "active": q.Get("active"), "cert": q.Get("cert"), "domain": q.Get("domain"),
			"task": q.Get("task"), "q": q.Get("q")},
		"Done": q.Get("done"),
	})
}

func (a *App) adminQuestionsBulk(w http.ResponseWriter, r *http.Request, c *Ctx) {
	r.ParseForm()
	ids := formIDs(r.PostForm["id"])
	set := map[string]string{
		"mark_reviewed":   "reviewed = 1",
		"mark_unreviewed": "reviewed = 0",
		"activate":        "active = 1",
		"deactivate":      "active = 0",
	}[r.PostForm.Get("action")]
	back := r.PostForm.Get("back")
	if !strings.HasPrefix(back, "/admin/questions/") {
		back = "/admin/questions/"
	}
	if set != "" && len(ids) > 0 {
		args := make([]any, len(ids))
		marks := make([]string, len(ids))
		for i, id := range ids {
			args[i], marks[i] = id, "?"
		}
		if _, err := a.db.Exec(`UPDATE questions SET `+set+` WHERE id IN (`+strings.Join(marks, ",")+`)`, args...); err != nil {
			a.serverError(w, err)
			return
		}
	}
	sep := "?"
	if strings.Contains(back, "?") {
		sep = "&"
	}
	n := len(ids)
	if set == "" {
		n = 0
	}
	http.Redirect(w, r, fmt.Sprintf("%s%sdone=%d", back, sep, n), http.StatusSeeOther)
}

type ChoiceForm struct {
	I       int
	ID      int64
	Text    string
	Why     string
	Correct bool
}

type QuestionForm struct {
	ID               int64
	Key, Text, Expl  string
	SourceURL        string
	DomainID, TaskID int64
	Reviewed, Active bool
	Choices          []ChoiceForm
}

const blankChoices = 2

func (a *App) adminQuestionForm(w http.ResponseWriter, r *http.Request, c *Ctx) {
	form := QuestionForm{Active: true}
	if r.PathValue("id") != "" {
		q, err := a.questionByID(pathID(r, "id"))
		if err != nil {
			a.fail(w, r, err)
			return
		}
		form = QuestionForm{ID: q.ID, Key: q.Key, Text: q.Text, Expl: q.Expl, SourceURL: q.SourceURL,
			DomainID: q.DomainID, TaskID: q.TaskID.Int64, Reviewed: q.Reviewed, Active: q.Active}
		for _, ch := range q.Choices {
			form.Choices = append(form.Choices, ChoiceForm{ID: ch.ID, Text: ch.Text, Why: ch.Why, Correct: ch.Correct})
		}
	} else {
		form.Choices = make([]ChoiceForm, 4)
	}
	a.renderQuestionForm(w, c, form, "", r.URL.Query().Get("saved") == "1")
}

func (a *App) renderQuestionForm(w http.ResponseWriter, c *Ctx, form QuestionForm, errMsg string, saved bool) {
	for i := 0; i < blankChoices; i++ {
		form.Choices = append(form.Choices, ChoiceForm{})
	}
	for i := range form.Choices {
		form.Choices[i].I = i
	}
	domains, _ := a.domainOptions()
	tasks, _ := a.taskOptions()
	c.render(w, 200, "admin_question.html", map[string]any{
		"Form": form, "Domains": domains, "Tasks": tasks, "Error": errMsg, "Saved": saved,
	})
}

var keyPattern = regexp.MustCompile(`^[-a-zA-Z0-9_]{1,80}$`)

func (a *App) adminQuestionSave(w http.ResponseWriter, r *http.Request, c *Ctx) {
	r.ParseForm()
	p := r.PostForm
	form := QuestionForm{
		ID: pathID(r, "id"), Key: strings.TrimSpace(p.Get("key")), Text: strings.TrimSpace(p.Get("text")),
		Expl: strings.TrimSpace(p.Get("explanation")), SourceURL: strings.TrimSpace(p.Get("source_url")),
		DomainID: int64(atoi(p.Get("domain"))), TaskID: int64(atoi(p.Get("task"))),
		Reviewed: p.Get("reviewed") == "1", Active: p.Get("active") == "1",
	}
	correct, remove := map[string]bool{}, map[string]bool{}
	for _, v := range p["correct"] {
		correct[v] = true
	}
	for _, v := range p["delete"] {
		remove[v] = true
	}
	var kept []ChoiceForm
	var dropped []int64
	for i := 0; ; i++ {
		idx := fmt.Sprint(i)
		text, present := p["choice_text_"+idx]
		if !present {
			break
		}
		ch := ChoiceForm{ID: int64(atoi(p.Get("choice_id_" + idx))), Text: strings.TrimSpace(text[0]),
			Why: strings.TrimSpace(p.Get("choice_why_" + idx)), Correct: correct[idx]}
		switch {
		case ch.ID != 0 && (remove[idx] || ch.Text == ""):
			dropped = append(dropped, ch.ID)
		case ch.Text == "":
		default:
			kept = append(kept, ch)
		}
	}
	form.Choices = kept

	right := 0
	for _, ch := range kept {
		if ch.Correct {
			right++
		}
	}
	problem := ""
	switch {
	case form.ID == 0 && !keyPattern.MatchString(form.Key):
		problem = "Give the question a short key: letters, digits, dashes and underscores."
	case form.Text == "" || form.Expl == "":
		problem = "The question and the explanation can't be empty."
	case !strings.HasPrefix(form.SourceURL, "https://") && !strings.HasPrefix(form.SourceURL, "http://"):
		problem = "The source must be a web address."
	case form.DomainID == 0:
		problem = "Choose a topic area."
	case len(kept) < 2 || right == 0 || right == len(kept):
		problem = "Add at least two choices, with at least one right and at least one wrong."
	}
	if problem != "" {
		a.renderQuestionForm(w, c, form, problem, false)
		return
	}
	var taskID any
	if form.TaskID > 0 {
		taskID = form.TaskID
	}
	tx, err := a.db.Begin()
	if err != nil {
		a.serverError(w, err)
		return
	}
	defer tx.Rollback()
	if form.ID == 0 {
		res, err := tx.Exec(`INSERT INTO questions (domain_id, task_id, key, text, explanation, source_url, reviewed, active)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, form.DomainID, taskID, form.Key, form.Text, form.Expl, form.SourceURL,
			b2i(form.Reviewed), b2i(form.Active))
		if err != nil {
			msg := "Could not save the question."
			if strings.Contains(err.Error(), "UNIQUE") {
				msg = "Another question already uses that key."
			} else if strings.Contains(err.Error(), "FOREIGN KEY") {
				msg = "That topic area or topic doesn't exist."
			}
			a.renderQuestionForm(w, c, form, msg, false)
			return
		}
		form.ID, _ = res.LastInsertId()
	} else if _, err := tx.Exec(`UPDATE questions SET domain_id = ?, task_id = ?, text = ?, explanation = ?,
		source_url = ?, reviewed = ?, active = ? WHERE id = ?`, form.DomainID, taskID, form.Text, form.Expl,
		form.SourceURL, b2i(form.Reviewed), b2i(form.Active), form.ID); err != nil {
		a.serverError(w, err)
		return
	}
	for _, id := range dropped {
		if _, err := tx.Exec(`DELETE FROM choices WHERE id = ? AND question_id = ?`, id, form.ID); err != nil {
			a.serverError(w, err)
			return
		}
	}
	for _, ch := range kept {
		var err error
		if ch.ID != 0 {
			_, err = tx.Exec(`UPDATE choices SET text = ?, correct = ?, why = ? WHERE id = ? AND question_id = ?`,
				ch.Text, b2i(ch.Correct), ch.Why, ch.ID, form.ID)
		} else {
			_, err = tx.Exec(`INSERT INTO choices (question_id, text, correct, why) VALUES (?, ?, ?, ?)`,
				form.ID, ch.Text, b2i(ch.Correct), ch.Why)
		}
		if err != nil {
			a.serverError(w, err)
			return
		}
	}
	if err := tx.Commit(); err != nil {
		a.serverError(w, err)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/admin/questions/%d/?saved=1", form.ID), http.StatusSeeOther)
}
