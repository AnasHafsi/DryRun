package main

import (
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

type env struct {
	t      *testing.T
	a      *App
	srv    *httptest.Server
	cert   *Cert
	alice  *User
	client *http.Client
}

func newEnv(t *testing.T) *env {
	t.Helper()
	cfg := loadConfig()
	cfg.DataDir = t.TempDir()
	db, err := openDB(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	a, err := newApp(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.importPacks(false); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(a.Handler())
	t.Cleanup(srv.Close)
	e := &env{t: t, a: a, srv: srv}
	e.cert, err = a.certBySlug("aws-clf-c02")
	if err != nil {
		t.Fatal(err)
	}
	e.alice, err = a.createUser("alice", "correct-horse", false)
	if err != nil {
		t.Fatal(err)
	}
	e.client = e.newClient()
	return e
}

func (e *env) newClient() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func (e *env) do(c *http.Client, method, path string, form url.Values, hdr map[string]string) (*http.Response, string) {
	e.t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, _ := http.NewRequest(method, e.srv.URL+path, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func (e *env) get(path string) (*http.Response, string) { return e.do(e.client, "GET", path, nil, nil) }
func (e *env) post(path string, form url.Values) (*http.Response, string) {
	return e.do(e.client, "POST", path, form, nil)
}

func (e *env) login(c *http.Client, user, pass string) *http.Response {
	resp, _ := e.do(c, "POST", "/login/", url.Values{"username": {user}, "password": {pass}}, nil)
	return resp
}

func (e *env) signIn() {
	e.t.Helper()
	if resp := e.login(e.client, "alice", "correct-horse"); resp.StatusCode != 303 {
		e.t.Fatalf("login status %d", resp.StatusCode)
	}
}

func (e *env) question(key string) *Question {
	e.t.Helper()
	var id int64
	if err := e.a.db.QueryRow(`SELECT id FROM questions WHERE key = ?`, key).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	q, err := e.a.questionByID(id)
	if err != nil {
		e.t.Fatal(err)
	}
	return q
}

func (e *env) firstQuestion() *Question {
	var key string
	e.a.db.QueryRow(`SELECT key FROM questions ORDER BY id LIMIT 1`).Scan(&key)
	return e.question(key)
}

func (e *env) choiceIDs(q *Question, correct bool, n int) []string {
	var out []string
	for _, c := range q.Choices {
		if c.Correct == correct && len(out) < n {
			out = append(out, itoa(c.ID))
		}
	}
	return out
}

func (e *env) answer(q *Question, correct bool, extra url.Values) (*http.Response, string) {
	ids := e.choiceIDs(q, correct, 10)
	if !correct {
		ids = ids[:1]
	}
	form := url.Values{"choice": ids}
	for k, v := range extra {
		form[k] = v
	}
	return e.post(fmt.Sprintf("/q/%d/answer/", q.ID), form)
}

func contains(t *testing.T, body, want string) {
	t.Helper()
	if !strings.Contains(body, want) {
		t.Fatalf("expected %q in body:\n%.600s", want, body)
	}
}

func notContains(t *testing.T, body, bad string) {
	t.Helper()
	if strings.Contains(body, bad) {
		t.Fatalf("did not expect %q in body", bad)
	}
}

func status(t *testing.T, resp *http.Response, want int, what string) {
	t.Helper()
	if resp.StatusCode != want {
		t.Fatalf("%s: status %d, want %d (location %q)", what, resp.StatusCode, want, resp.Header.Get("Location"))
	}
}

func TestLoginRequired(t *testing.T) {
	e := newEnv(t)
	for _, p := range []string{"/", "/c/aws-clf-c02/practice/"} {
		resp, _ := e.get(p)
		status(t, resp, 302, p)
		if got, want := resp.Header.Get("Location"), "/login/?next="+url.QueryEscape(p); got != want {
			t.Fatalf("redirect %q, want %q", got, want)
		}
	}
	resp, body := e.get("/manifest.webmanifest")
	status(t, resp, 200, "manifest")
	contains(t, body, `"start_url":"/"`)
	resp, body = e.get("/healthz")
	status(t, resp, 200, "healthz")
	if body != "ok" {
		t.Fatalf("healthz body %q", body)
	}
}

func TestLoginAndLogout(t *testing.T) {
	e := newEnv(t)
	resp, body := e.do(e.client, "POST", "/login/", url.Values{"username": {"alice"}, "password": {"nope"}}, nil)
	status(t, resp, 200, "bad login")
	contains(t, body, "don't match")
	resp, _ = e.do(e.client, "POST", "/login/", url.Values{"username": {"ALICE"}, "password": {"correct-horse"}, "next": {"/c/aws-clf-c02/"}}, nil)
	status(t, resp, 303, "good login, any case")
	if resp.Header.Get("Location") != "/c/aws-clf-c02/" {
		t.Fatalf("next not followed: %q", resp.Header.Get("Location"))
	}
	if resp, _ := e.get("/"); resp.StatusCode != 200 {
		t.Fatalf("home after login: %d", resp.StatusCode)
	}
	resp, _ = e.post("/logout/", url.Values{})
	status(t, resp, 303, "logout")
	resp, _ = e.get("/")
	status(t, resp, 302, "home after logout")
}

func TestLoginNextCannotLeaveSite(t *testing.T) {
	e := newEnv(t)
	for _, next := range []string{"https://evil.example/", "//evil.example/", `/\evil.example`} {
		resp, _ := e.do(e.newClient(), "POST", "/login/", url.Values{"username": {"alice"}, "password": {"correct-horse"}, "next": {next}}, nil)
		if resp.Header.Get("Location") != "/" {
			t.Fatalf("next %q went to %q", next, resp.Header.Get("Location"))
		}
	}
}

func TestRateLimitLocksAfterFiveFailures(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 4; i++ {
		resp := e.login(e.newClient(), "alice", "wrong")
		status(t, resp, 200, "failure")
	}
	resp, body := e.do(e.newClient(), "POST", "/login/", url.Values{"username": {"alice"}, "password": {"wrong"}}, nil)
	status(t, resp, 429, "fifth failure locks")
	contains(t, body, "Login locked")
	// even the right password is refused while locked
	resp = e.login(e.newClient(), "alice", "correct-horse")
	status(t, resp, 429, "right password while locked")
	// ...for the username, wherever it comes from
	resp, _ = e.do(e.newClient(), "POST", "/login/", url.Values{"username": {"alice"}, "password": {"correct-horse"}}, nil)
	status(t, resp, 429, "same username again")
	// another person is not affected
	if _, err := e.a.createUser("bob", "another-pass", false); err != nil {
		t.Fatal(err)
	}
	e.a.db.Exec(`DELETE FROM login_failures WHERE username = 'alice'`)
	e.a.db.Exec(`INSERT INTO login_failures (ip, username, at) VALUES ('10.9.9.9', 'x', ?)`, time.Now().Unix())
	resp = e.login(e.newClient(), "bob", "another-pass")
	status(t, resp, 303, "other user")
}

func TestRateLimitUsesRealIPBehindProxy(t *testing.T) {
	e := newEnv(t)
	e.a.cfg.BehindProxy = true
	hdr := func(ip string) map[string]string { return map[string]string{"X-Real-IP": ip} }
	for i := 0; i < 5; i++ {
		e.do(e.newClient(), "POST", "/login/", url.Values{"username": {"user" + strconv.Itoa(i)}, "password": {"x"}}, hdr("203.0.113.7"))
	}
	resp, _ := e.do(e.newClient(), "POST", "/login/", url.Values{"username": {"alice"}, "password": {"correct-horse"}}, hdr("203.0.113.7"))
	status(t, resp, 429, "same real IP is locked")
	resp, _ = e.do(e.newClient(), "POST", "/login/", url.Values{"username": {"alice"}, "password": {"correct-horse"}}, hdr("203.0.113.8"))
	status(t, resp, 303, "different real IP is not")
	// without the proxy setting the header is ignored, so it cannot be used to dodge the limit
	e.a.cfg.BehindProxy = false
	e.a.db.Exec(`DELETE FROM login_failures`)
	for i := 0; i < 5; i++ {
		e.do(e.newClient(), "POST", "/login/", url.Values{"username": {"u" + strconv.Itoa(i)}, "password": {"x"}}, hdr("198.51.100."+strconv.Itoa(i)))
	}
	resp, _ = e.do(e.newClient(), "POST", "/login/", url.Values{"username": {"alice"}, "password": {"correct-horse"}}, hdr("198.51.100.99"))
	status(t, resp, 429, "spoofed header ignored")
}

func TestCrossSitePostIsRefused(t *testing.T) {
	e := newEnv(t)
	e.signIn()
	resp, _ := e.do(e.client, "POST", "/logout/", url.Values{}, map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example"})
	status(t, resp, 403, "cross-site logout")
	resp, _ = e.do(e.client, "POST", "/logout/", url.Values{}, map[string]string{"Sec-Fetch-Site": "same-origin"})
	status(t, resp, 303, "same-origin logout")
}

func TestPagesRender(t *testing.T) {
	e := newEnv(t)
	e.signIn()
	for _, p := range []string{"/", "/c/aws-clf-c02/", "/c/aws-clf-c02/practice/", "/c/aws-clf-c02/practice/?domain=2",
		"/c/aws-clf-c02/practice/?round=1&new=1", "/password/"} {
		resp, body := e.get(p)
		status(t, resp, 200, p)
		notContains(t, body, "&lt;no value&gt;")
		notContains(t, body, "<no value>")
	}
	resp, _ := e.get("/c/aws-clf-c02/practice/?domain=99")
	status(t, resp, 404, "unknown domain")
	resp, _ = e.get("/c/nope/")
	status(t, resp, 404, "unknown certificate")
}

func TestAnswerIsGradedAndSaved(t *testing.T) {
	e := newEnv(t)
	e.signIn()
	q := e.firstQuestion()
	_, body := e.answer(q, true, nil)
	contains(t, body, "Correct")
	_, body = e.answer(q, false, nil)
	contains(t, body, "Not quite")
	var n int
	e.a.db.QueryRow(`SELECT COUNT(*) FROM attempts WHERE user_id = ?`, e.alice.ID).Scan(&n)
	if n != 2 {
		t.Fatalf("attempts %d, want 2", n)
	}
	// a partial answer to a multiple-choice question is wrong
	var multi *Question
	for _, key := range []string{"cia-triad", "tco-onprem"} {
		_ = key
	}
	rows, _ := e.a.db.Query(`SELECT question_id FROM choices WHERE correct = 1 GROUP BY question_id HAVING COUNT(*) = 2 LIMIT 1`)
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		multi, _ = e.a.questionByID(id)
	}
	rows.Close()
	if multi == nil {
		t.Skip("no multi-answer question")
	}
	resp, body := e.post(fmt.Sprintf("/q/%d/answer/", multi.ID), url.Values{"choice": e.choiceIDs(multi, true, 1)})
	status(t, resp, 200, "partial")
	contains(t, body, "Not quite")
	_, body = e.post(fmt.Sprintf("/q/%d/answer/", multi.ID), url.Values{"choice": e.choiceIDs(multi, true, 2)})
	contains(t, body, "Correct")
}

func TestAnswerRejectsBadInput(t *testing.T) {
	e := newEnv(t)
	e.signIn()
	q := e.firstQuestion()
	other := e.question("agility")
	for name, form := range map[string]url.Values{
		"nothing":        {},
		"not a number":   {"choice": {"abc"}},
		"another's pick": {"choice": {itoa(other.Choices[0].ID)}},
	} {
		resp, body := e.post(fmt.Sprintf("/q/%d/answer/", q.ID), form)
		status(t, resp, 400, name)
		contains(t, body, "Choose an answer first.")
	}
	resp, _ := e.post("/q/999999/answer/", url.Values{"choice": {"1"}})
	status(t, resp, 404, "missing question")
	e.a.db.Exec(`UPDATE questions SET active = 0 WHERE id = ?`, q.ID)
	resp, _ = e.answer(q, true, nil)
	status(t, resp, 404, "inactive question")
}

func TestRoundFlow(t *testing.T) {
	e := newEnv(t)
	e.signIn()
	extra := url.Values{"round": {"1"}}
	seen := map[int64]bool{}
	for i := 1; i <= 5; i++ {
		_, body := e.do(e.client, "GET", "/c/aws-clf-c02/practice/?round=1"+map[bool]string{true: "&new=1"}[i == 1], nil, map[string]string{"HX-Request": "true"})
		contains(t, body, fmt.Sprintf("Question %d of 5", i))
		m := regexp.MustCompile(`/q/(\d+)/answer/`).FindStringSubmatch(body)
		if m == nil {
			t.Fatalf("no question in round step %d:\n%.400s", i, body)
		}
		id, _ := strconv.ParseInt(m[1], 10, 64)
		if seen[id] {
			t.Fatal("question repeated in a round")
		}
		seen[id] = true
		q, _ := e.a.questionByID(id)
		_, fb := e.answer(q, i%2 == 1, extra)
		contains(t, fb, `class="tally round"`)
	}
	_, body := e.do(e.client, "GET", "/c/aws-clf-c02/practice/?round=1", nil, map[string]string{"HX-Request": "true"})
	contains(t, body, "of 5 right")
	contains(t, body, "Another round")
	// the mistakes list now has the two wrong ones
	_, body = e.get("/c/aws-clf-c02/")
	contains(t, body, "Review my mistakes")
	contains(t, body, "2 to fix")
	_, body = e.get("/c/aws-clf-c02/practice/?round=1&new=1&mistakes=1")
	contains(t, body, "Question 1 of 2")
}

func TestMistakesModeWithNothingToFix(t *testing.T) {
	e := newEnv(t)
	e.signIn()
	_, body := e.get("/c/aws-clf-c02/practice/?round=1&new=1&mistakes=1")
	contains(t, body, "Nothing to fix")
}

func TestHTMXGetsAFragment(t *testing.T) {
	e := newEnv(t)
	e.signIn()
	_, full := e.get("/c/aws-clf-c02/practice/")
	_, frag := e.do(e.client, "GET", "/c/aws-clf-c02/practice/", nil, map[string]string{"HX-Request": "true"})
	contains(t, full, "<!doctype html>")
	notContains(t, frag, "<!doctype html>")
	contains(t, frag, "Check answer")
}

func TestExamFlow(t *testing.T) {
	e := newEnv(t)
	e.signIn()
	resp, _ := e.post("/c/aws-clf-c02/exam/", url.Values{})
	status(t, resp, 303, "start")
	loc := resp.Header.Get("Location")
	resp2, _ := e.post("/c/aws-clf-c02/exam/", url.Values{})
	if resp2.Header.Get("Location") != loc {
		t.Fatalf("a running exam should be resumed: %q vs %q", resp2.Header.Get("Location"), loc)
	}
	var examID int64
	e.a.db.QueryRow(`SELECT id FROM exams`).Scan(&examID)
	exam, _ := e.a.examByID(examID, e.alice.ID)
	if len(exam.QuestionIDs) != 65 {
		t.Fatalf("exam has %d questions, want 65", len(exam.QuestionIDs))
	}
	// answer the first 10 right, the next 5 wrong, leave the rest
	for i, id := range exam.QuestionIDs[:15] {
		q, _ := e.a.questionByID(id)
		ids := e.choiceIDs(q, true, 10)
		if i >= 10 {
			ids = e.choiceIDs(q, false, 1)
		}
		resp, _ := e.post(fmt.Sprintf("/exam/%d/?n=%d", examID, i+1), url.Values{"choice": ids, "goto": {strconv.Itoa(i + 2)}})
		status(t, resp, 303, "save answer")
	}
	_, body := e.get(fmt.Sprintf("/exam/%d/?n=1", examID))
	contains(t, body, "15 of 65 answered")
	contains(t, body, "Question 1 of 65")
	resp, _ = e.post(fmt.Sprintf("/exam/%d/finish/", examID), url.Values{})
	status(t, resp, 303, "finish")
	_, body = e.get(fmt.Sprintf("/exam/%d/result/", examID))
	contains(t, body, "10 of 65 right")
	contains(t, body, "To review (55)")
	contains(t, body, "Answered right (10)")
	// finishing twice does not grade twice
	e.post(fmt.Sprintf("/exam/%d/finish/", examID), url.Values{})
	var attempts int
	e.a.db.QueryRow(`SELECT COUNT(*) FROM attempts`).Scan(&attempts)
	if attempts != 15 {
		t.Fatalf("attempts %d, want 15 (only answered questions count)", attempts)
	}
	// another person cannot open it
	if _, err := e.a.createUser("bob", "another-pass", false); err != nil {
		t.Fatal(err)
	}
	bob := e.newClient()
	e.login(bob, "bob", "another-pass")
	resp, _ = e.do(bob, "GET", fmt.Sprintf("/exam/%d/result/", examID), nil, nil)
	status(t, resp, 404, "someone else's exam")
	// the question page of a finished exam goes to the result
	resp, _ = e.get(fmt.Sprintf("/exam/%d/", examID))
	status(t, resp, 303, "finished exam")
}

func TestExamEndsAtDeadline(t *testing.T) {
	e := newEnv(t)
	e.signIn()
	resp, _ := e.post("/c/aws-clf-c02/exam/", url.Values{})
	loc := resp.Header.Get("Location")
	e.a.db.Exec(`UPDATE exams SET deadline = ?`, time.Now().Add(-time.Minute).Unix())
	resp, _ = e.get(loc)
	status(t, resp, 303, "past the deadline")
	var score *int
	var finished any
	e.a.db.QueryRow(`SELECT score, finished FROM exams`).Scan(&score, &finished)
	if score == nil || *score != 0 || finished == nil {
		t.Fatalf("expired exam should be finished with 0, got %v %v", score, finished)
	}
}

func TestExamQuotasFollowWeights(t *testing.T) {
	domains := []Domain{{ID: 1, Weight: 24}, {ID: 2, Weight: 30}, {ID: 3, Weight: 34}, {ID: 4, Weight: 12}}
	q := examQuotas(domains, map[int64]int{1: 100, 2: 100, 3: 100, 4: 100}, 65)
	sum := 0
	for _, n := range q {
		sum += n
	}
	if sum != 65 {
		t.Fatalf("quota total %d", sum)
	}
	if q[3] < q[2] || q[2] < q[1] || q[1] < q[4] {
		t.Fatalf("quotas should follow weights: %v", q)
	}
	// a small domain is capped, and the slots go elsewhere
	q = examQuotas(domains, map[int64]int{1: 2, 2: 100, 3: 100, 4: 100}, 65)
	if q[1] != 2 {
		t.Fatalf("capped domain got %d", q[1])
	}
	q = examQuotas(domains, map[int64]int{1: 1, 2: 1, 3: 1, 4: 1}, 65)
	if q[1]+q[2]+q[3]+q[4] != 4 {
		t.Fatalf("cannot exceed the bank: %v", q)
	}
}

func TestShuffleIsStableForASeed(t *testing.T) {
	e := newEnv(t)
	q := e.firstQuestion()
	a, b := shuffledChoices(q, 42), shuffledChoices(q, 42)
	for i := range a {
		if a[i].ID != b[i].ID {
			t.Fatal("same seed gave different order")
		}
	}
	differs := false
	for s := int64(0); s < 20 && !differs; s++ {
		c := shuffledChoices(q, s)
		for i := range c {
			if c[i].ID != a[i].ID {
				differs = true
			}
		}
	}
	if !differs {
		t.Fatal("seeds never change the order")
	}
}

func TestReviewFlag(t *testing.T) {
	e := newEnv(t)
	e.signIn()
	e.a.db.Exec(`UPDATE questions SET reviewed = 0`)
	_, body := e.get("/c/aws-clf-c02/practice/")
	contains(t, body, "Not reviewed yet")
	q := e.firstQuestion()
	_, body = e.answer(q, true, nil)
	contains(t, body, "No person has checked this answer yet")
	e.a.db.Exec(`UPDATE questions SET reviewed = 1`)
	_, body = e.get("/c/aws-clf-c02/practice/")
	notContains(t, body, "Not reviewed yet")
	_, body = e.answer(q, true, nil)
	notContains(t, body, "Not reviewed yet")
}

func TestCoverageIsStaffOnly(t *testing.T) {
	e := newEnv(t)
	e.signIn()
	resp, _ := e.get("/c/aws-clf-c02/coverage/")
	status(t, resp, 404, "non-staff")
	if _, err := e.a.createUser("boss", "boss-password", true); err != nil {
		t.Fatal(err)
	}
	boss := e.newClient()
	e.login(boss, "boss", "boss-password")
	resp, body := e.do(boss, "GET", "/c/aws-clf-c02/coverage/", nil, nil)
	status(t, resp, 200, "staff")
	contains(t, body, "active questions by exam guide topic")
	contains(t, body, "1.1 ")
}

func TestPasswordChange(t *testing.T) {
	e := newEnv(t)
	e.signIn()
	other := e.newClient()
	e.login(other, "alice", "correct-horse")
	resp, body := e.post("/password/", url.Values{"old_password": {"wrong"}, "new_password1": {"new-password-1"}, "new_password2": {"new-password-1"}})
	status(t, resp, 200, "wrong old")
	contains(t, body, "entered incorrectly")
	_, body = e.post("/password/", url.Values{"old_password": {"correct-horse"}, "new_password1": {"12345678"}, "new_password2": {"12345678"}})
	contains(t, body, "entirely numeric")
	_, body = e.post("/password/", url.Values{"old_password": {"correct-horse"}, "new_password1": {"new-password-1"}, "new_password2": {"different-1"}})
	contains(t, body, "match")
	resp, _ = e.post("/password/", url.Values{"old_password": {"correct-horse"}, "new_password1": {"new-password-1"}, "new_password2": {"new-password-1"}})
	status(t, resp, 303, "changed")
	if resp, _ := e.get("/"); resp.StatusCode != 200 {
		t.Fatal("this device should stay signed in")
	}
	if resp, _ := e.do(other, "GET", "/", nil, nil); resp.StatusCode != 302 {
		t.Fatal("other devices should be signed out")
	}
	if e.login(e.newClient(), "alice", "new-password-1").StatusCode != 303 {
		t.Fatal("new password should work")
	}
	if e.login(e.newClient(), "alice", "correct-horse").StatusCode == 303 {
		t.Fatal("old password should not work")
	}
}

func TestDjangoPasswordsStillWork(t *testing.T) {
	salt, iterations := "abcDEF123", 1000
	key, err := pbkdf2.Key(sha256.New, "from-django", []byte(salt), iterations, 32)
	if err != nil {
		t.Fatal(err)
	}
	encoded := fmt.Sprintf("pbkdf2_sha256$%d$%s$%s", iterations, salt, base64.StdEncoding.EncodeToString(key))
	if ok, upgrade := checkPassword("from-django", encoded); !ok || !upgrade {
		t.Fatalf("django hash: ok=%v upgrade=%v", ok, upgrade)
	}
	if ok, _ := checkPassword("wrong", encoded); ok {
		t.Fatal("wrong password accepted")
	}
	// a successful login upgrades the stored hash
	e := newEnv(t)
	e.a.db.Exec(`UPDATE users SET password_hash = ? WHERE username = 'alice'`, encoded)
	if e.login(e.newClient(), "alice", "from-django").StatusCode != 303 {
		t.Fatal("login with a django hash failed")
	}
	var hash string
	e.a.db.QueryRow(`SELECT password_hash FROM users WHERE username = 'alice'`).Scan(&hash)
	if !strings.HasPrefix(hash, "argon2id$") {
		t.Fatalf("hash not upgraded: %.20s", hash)
	}
}

func TestDisabledUserCannotSignIn(t *testing.T) {
	e := newEnv(t)
	e.signIn()
	e.a.db.Exec(`UPDATE users SET is_active = 0`)
	resp, _ := e.get("/")
	status(t, resp, 302, "disabled user with a live session")
	if e.login(e.newClient(), "alice", "correct-horse").StatusCode == 303 {
		t.Fatal("disabled user signed in")
	}
}

func TestBootstrapCreatesAdminOnce(t *testing.T) {
	cfg := loadConfig()
	cfg.DataDir = t.TempDir()
	db, err := openDB(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a, err := newApp(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ADMIN_PASSWORD", "first-run-pass")
	if err := a.bootstrap(); err != nil {
		t.Fatal(err)
	}
	if err := a.bootstrap(); err != nil {
		t.Fatal(err)
	}
	if n, _ := a.userCount(); n != 1 {
		t.Fatalf("users %d, want 1", n)
	}
	u := a.authenticate("admin", "first-run-pass")
	if u == nil || !u.IsStaff {
		t.Fatal("admin cannot sign in")
	}
}

func TestReimportKeepsAdminEdits(t *testing.T) {
	e := newEnv(t)
	q := e.firstQuestion()
	e.a.db.Exec(`UPDATE questions SET text = 'edited', reviewed = 1 WHERE id = ?`, q.ID)
	report, err := e.a.importPacks(false)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, report, "0 added, 0 updated")
	got, _ := e.a.questionByID(q.ID)
	if got.Text != "edited" {
		t.Fatal("re-import overwrote an edit")
	}
	var before []int64
	for _, c := range q.Choices {
		before = append(before, c.ID)
	}
	if _, err := e.a.importPacks(true); err != nil {
		t.Fatal(err)
	}
	got, _ = e.a.questionByID(q.ID)
	if got.Text == "edited" || got.Reviewed {
		t.Fatal("--update should overwrite and clear the reviewed flag")
	}
	for i, c := range got.Choices {
		if c.ID != before[i] {
			t.Fatal("choice ids should stay the same")
		}
	}
}

func TestPackCounts(t *testing.T) {
	e := newEnv(t)
	for _, want := range []struct {
		slug                               string
		questions, choices, domains, tasks int
	}{
		{"aws-clf-c02", 164, 664, 4, 19},
		{"aws-saa-c03", 181, 725, 4, 14},
		{"aws-dva-c03", 141, 576, 4, 12},
		{"aws-soa-c03", 140, 574, 5, 13},
	} {
		var questions, choices, domains, tasks int
		e.a.db.QueryRow(`SELECT COUNT(*) FROM questions q JOIN domains d ON d.id = q.domain_id JOIN certifications c ON c.id = d.cert_id WHERE c.slug = ?`, want.slug).Scan(&questions)
		e.a.db.QueryRow(`SELECT COUNT(*) FROM choices ch JOIN questions q ON q.id = ch.question_id JOIN domains d ON d.id = q.domain_id JOIN certifications c ON c.id = d.cert_id WHERE c.slug = ?`, want.slug).Scan(&choices)
		e.a.db.QueryRow(`SELECT COUNT(*) FROM domains d JOIN certifications c ON c.id = d.cert_id WHERE c.slug = ?`, want.slug).Scan(&domains)
		e.a.db.QueryRow(`SELECT COUNT(*) FROM tasks t JOIN domains d ON d.id = t.domain_id JOIN certifications c ON c.id = d.cert_id WHERE c.slug = ?`, want.slug).Scan(&tasks)
		if questions != want.questions || choices != want.choices || domains != want.domains || tasks != want.tasks {
			t.Fatalf("%s: questions %d, choices %d, domains %d, tasks %d", want.slug, questions, choices, domains, tasks)
		}
	}
	var noSource int
	e.a.db.QueryRow(`SELECT COUNT(*) FROM questions WHERE source_url NOT LIKE 'https://%' OR explanation = ''`).Scan(&noSource)
	if noSource != 0 {
		t.Fatalf("%d questions have no source link or explanation", noSource)
	}
}

func TestBackup(t *testing.T) {
	e := newEnv(t)
	dir := filepath.Join(e.a.cfg.DataDir, "backups")
	os.MkdirAll(dir, 0o755)
	for i := 0; i < 3; i++ {
		os.WriteFile(filepath.Join(dir, fmt.Sprintf("db-2020010%d-000000.sqlite3", i)), []byte("x"), 0o644)
	}
	p, err := e.a.backup(2)
	if err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(p); err != nil || st.Size() < 1000 {
		t.Fatalf("backup missing or empty: %v", err)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "db-*.sqlite3"))
	if len(files) != 2 {
		t.Fatalf("kept %d backups, want 2: %v", len(files), files)
	}
}

func TestSessionsExpire(t *testing.T) {
	e := newEnv(t)
	e.signIn()
	e.a.db.Exec(`UPDATE sessions SET expires = ?`, time.Now().Add(-time.Hour).Unix())
	resp, _ := e.get("/")
	status(t, resp, 302, "expired session")
}

func TestStaticAssetsAreCacheable(t *testing.T) {
	e := newEnv(t)
	_, body := e.get("/login/")
	m := regexp.MustCompile(`/static/app\.css\?v=[0-9a-f]{10}`).FindString(body)
	if m == "" {
		t.Fatal("css link has no version")
	}
	resp, css := e.get(m)
	status(t, resp, 200, "css")
	if !strings.Contains(resp.Header.Get("Cache-Control"), "immutable") {
		t.Fatalf("cache header %q", resp.Header.Get("Cache-Control"))
	}
	contains(t, css, "@font-face")
	resp, _ = e.get("/static/fonts/literata-latin-wght-normal.woff2")
	status(t, resp, 200, "font")
}

func TestHomeShowsProgressAndExamShowsLegend(t *testing.T) {
	e := newEnv(t)
	e.signIn()
	_, body := e.get("/")
	contains(t, body, "0 of 164 questions right")
	q := e.firstQuestion()
	e.answer(q, true, nil)
	_, body = e.get("/")
	contains(t, body, "1 of 164 questions right")
	contains(t, body, `style="width: 1%"`)
	resp, _ := e.post("/c/aws-clf-c02/exam/", url.Values{})
	_, body = e.get(resp.Header.Get("Location"))
	contains(t, body, "this question")
	contains(t, body, `aria-current="step"`)
	contains(t, body, `role="timer"`)
	contains(t, body, "65 questions are unanswered")
}

// Motion must never run for people who asked for less of it.
func TestTransitionsRespectReducedMotion(t *testing.T) {
	css, err := assets.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	s := string(css)
	i := strings.Index(s, "@view-transition")
	if i < 0 {
		t.Fatal("page transitions are missing")
	}
	guard := strings.LastIndex(s[:i], "@media")
	if guard < 0 || !strings.HasPrefix(s[guard:], "@media (prefers-reduced-motion: no-preference)") {
		t.Fatal("page transitions must sit inside prefers-reduced-motion: no-preference")
	}
	if !strings.Contains(s, "@media (prefers-reduced-motion: reduce)") {
		t.Fatal("the reduced-motion overrides are missing")
	}
}

func TestThemeButtonIsASwitch(t *testing.T) {
	e := newEnv(t)
	_, body := e.get("/login/")
	contains(t, body, `id="theme"`)
	contains(t, body, `role="switch"`)
	contains(t, body, `aria-checked="false"`)
}

func TestPathsPage(t *testing.T) {
	e := newEnv(t)
	resp, _ := e.get("/paths/")
	if resp.StatusCode != 302 {
		t.Fatalf("signed out: want a redirect to login, got %d", resp.StatusCode)
	}
	e.signIn()
	_, body := e.get("/paths/")
	contains(t, body, "DevOps and platform")
	contains(t, body, "AWS Certified DevOps Engineer – Professional")
	contains(t, body, "CKAD")
	// the packs we have link to practice, the others say so
	contains(t, body, `href="/c/aws-clf-c02/"`)
	contains(t, body, `href="/c/aws-saa-c03/"`)
	contains(t, body, "Not in DryRun yet")
	_, home := e.get("/")
	contains(t, home, `href="/paths/"`)
}
