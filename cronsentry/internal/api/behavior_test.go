package api

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "github.com/lib/pq"
	"github.com/zigamedved/OpenSentry/internal/db"
	"github.com/zigamedved/OpenSentry/internal/models"
)

// These tests pin the job API as it behaves today. They talk to Postgres and
// fail when a status code, JSON field, or error string changes.

func TestMain(m *testing.M) {
	wd, err := os.Getwd()
	if err != nil {
		panic(err)
	}
	root := wd
	for {
		if _, statErr := os.Stat(filepath.Join(root, "go.mod")); statErr == nil {
			break
		}
		parent := filepath.Dir(root)
		if parent == root {
			panic("go.mod not found from " + wd)
		}
		root = parent
	}
	if err := os.Chdir(root); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

func TestJobLifecycleMatchesCurrentBehavior(t *testing.T) {
	srv := newBehaviorServer(t)

	empty := do(t, srv, http.MethodGet, "/api/jobs", "")
	if empty.StatusCode != http.StatusOK {
		t.Fatalf("list status = %d", empty.StatusCode)
	}
	if strings.TrimSpace(empty.Body) != "[]" {
		t.Fatalf("empty list = %q, want []", empty.Body)
	}
	if empty.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("cors = %q, want no allow-origin without an allowlisted Origin", empty.Header.Get("Access-Control-Allow-Origin"))
	}

	created := do(t, srv, http.MethodPost, "/api/jobs", `{
		"name": "Nightly backup",
		"description": "Daily database backup",
		"schedule": "0 0 * * *",
		"grace_time": 15
	}`)
	if created.StatusCode != http.StatusCreated {
		t.Fatalf("create status = %d body %s", created.StatusCode, created.Body)
	}
	job := decodeJob(t, created.Body)
	if job.ID == "" || job.Name != "Nightly backup" || job.Description != "Daily database backup" {
		t.Fatalf("created job = %+v", job)
	}
	if job.Schedule != "0 0 * * *" || job.GraceTime != 15 || job.Status != models.StatusHealthy {
		t.Fatalf("schedule/status = %s %d %s", job.Schedule, job.GraceTime, job.Status)
	}
	if job.Timezone != "UTC" {
		t.Fatalf("timezone = %q, want UTC for a job that omitted the field", job.Timezone)
	}
	if job.UserID != behaviorUserID {
		t.Fatalf("user_id = %q, want %q", job.UserID, behaviorUserID)
	}
	if job.PingToken == "" || job.PingToken == job.ID {
		t.Fatalf("ping_token = %q, id = %q", job.PingToken, job.ID)
	}
	if job.NextExpect.Before(time.Now().UTC().Add(-2 * time.Second)) {
		t.Fatalf("next_expect = %s", job.NextExpect)
	}
	if job.LastPing.IsZero() {
		t.Fatal("last_ping is zero")
	}

	listed := do(t, srv, http.MethodGet, "/api/jobs", "")
	jobs := decodeJobs(t, listed.Body)
	if len(jobs) != 1 || jobs[0].ID != job.ID {
		t.Fatalf("list = %+v", jobs)
	}

	got := do(t, srv, http.MethodGet, "/api/jobs/"+job.ID, "")
	if got.StatusCode != http.StatusOK {
		t.Fatalf("get status = %d", got.StatusCode)
	}
	if decodeJob(t, got.Body).ID != job.ID {
		t.Fatal("get returned a different job")
	}

	byID := do(t, srv, http.MethodPost, "/api/ping/"+job.ID, "")
	if byID.StatusCode != http.StatusNotFound || strings.TrimSpace(byID.Body) != "Job not found" {
		t.Fatalf("ping by job id = %d %q", byID.StatusCode, byID.Body)
	}
	pinged := do(t, srv, http.MethodPost, "/api/ping/"+job.PingToken, "")
	if pinged.StatusCode != http.StatusOK || pinged.Body != `{"status":"ok"}` {
		t.Fatalf("ping = %d %q", pinged.StatusCode, pinged.Body)
	}
	afterPing := decodeJob(t, do(t, srv, http.MethodGet, "/api/jobs/"+job.ID, "").Body)
	if afterPing.Status != models.StatusHealthy {
		t.Fatalf("status after ping = %s", afterPing.Status)
	}
	if afterPing.LastPing.Before(job.LastPing) {
		t.Fatalf("last_ping moved backwards: %s -> %s", job.LastPing, afterPing.LastPing)
	}
	if afterPing.NextExpect.IsZero() {
		t.Fatal("next_expect cleared by ping")
	}

	updated := do(t, srv, http.MethodPut, "/api/jobs/"+job.ID, `{"schedule":"0 12 * * *"}`)
	if updated.StatusCode != http.StatusOK {
		t.Fatalf("update status = %d body %s", updated.StatusCode, updated.Body)
	}
	afterUpdate := decodeJob(t, updated.Body)
	if afterUpdate.Schedule != "0 12 * * *" {
		t.Fatalf("schedule = %q", afterUpdate.Schedule)
	}
	if afterUpdate.NextExpect.Equal(afterPing.NextExpect) {
		t.Fatal("schedule change left next_expect unchanged")
	}
	if !afterUpdate.LastPing.Equal(afterPing.LastPing) {
		t.Fatalf("schedule change reset last_ping: %s -> %s", afterPing.LastPing, afterUpdate.LastPing)
	}
	if afterUpdate.Name != "Nightly backup" || afterUpdate.GraceTime != 15 {
		t.Fatalf("update changed unrelated fields: %+v", afterUpdate)
	}
	if afterUpdate.PingToken != job.PingToken {
		t.Fatalf("update changed ping token %q -> %q", job.PingToken, afterUpdate.PingToken)
	}

	deleted := do(t, srv, http.MethodDelete, "/api/jobs/"+job.ID, "")
	if deleted.StatusCode != http.StatusOK {
		t.Fatalf("delete status = %d", deleted.StatusCode)
	}
	missing := do(t, srv, http.MethodGet, "/api/jobs/"+job.ID, "")
	if missing.StatusCode != http.StatusNotFound || strings.TrimSpace(missing.Body) != "Job not found" {
		t.Fatalf("get after delete = %d %q", missing.StatusCode, missing.Body)
	}
}

func TestJobAPIRejectsInvalidInput(t *testing.T) {
	srv := newBehaviorServer(t)

	cases := []struct {
		name   string
		method string
		path   string
		body   string
		status int
		want   string
	}{
		{"invalid json", http.MethodPost, "/api/jobs", "{", http.StatusBadRequest, "Invalid request body"},
		{"missing name", http.MethodPost, "/api/jobs", `{"schedule":"0 0 * * *"}`, http.StatusBadRequest, "Name and schedule are required"},
		{"invalid cron", http.MethodPost, "/api/jobs", `{"name":"x","schedule":"not a cron"}`, http.StatusBadRequest, "Invalid CRON schedule provided"},
		{"unknown job", http.MethodGet, "/api/jobs/does-not-exist", "", http.StatusNotFound, "Job not found"},
		{"unknown ping", http.MethodPost, "/api/ping/does-not-exist", "", http.StatusNotFound, "Job not found"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := do(t, srv, tc.method, tc.path, tc.body)
			if resp.StatusCode != tc.status || strings.TrimSpace(resp.Body) != tc.want {
				t.Fatalf("got %d %q, want %d %q", resp.StatusCode, resp.Body, tc.status, tc.want)
			}
		})
	}

	created := decodeJob(t, do(t, srv, http.MethodPost, "/api/jobs", `{"name":"x","schedule":"0 0 * * *","grace_time":5}`).Body)
	badUpdate := do(t, srv, http.MethodPut, "/api/jobs/"+created.ID, `{"schedule":"not a cron"}`)
	if badUpdate.StatusCode != http.StatusBadRequest || strings.TrimSpace(badUpdate.Body) != "Invalid CRON schedule provided" {
		t.Fatalf("bad update = %d %q", badUpdate.StatusCode, badUpdate.Body)
	}
	unchanged := decodeJob(t, do(t, srv, http.MethodGet, "/api/jobs/"+created.ID, "").Body)
	if unchanged.Schedule != "0 0 * * *" {
		t.Fatalf("invalid update changed schedule to %q", unchanged.Schedule)
	}
}

func TestJobTimezone(t *testing.T) {
	srv := newBehaviorServer(t)

	omitted := decodeJob(t, do(t, srv, http.MethodPost, "/api/jobs", `{"name":"utc-default","schedule":"0 0 * * *","grace_time":5}`).Body)
	if omitted.Timezone != "UTC" {
		t.Fatalf("omitted timezone = %q", omitted.Timezone)
	}
	if omitted.NextExpect.UTC().Hour() != 0 || omitted.NextExpect.UTC().Minute() != 0 {
		t.Fatalf("UTC default next_expect = %s", omitted.NextExpect.UTC())
	}

	created := do(t, srv, http.MethodPost, "/api/jobs", `{
		"name":"ljubljana-backup",
		"schedule":"0 2 * * *",
		"timezone":"Europe/Ljubljana",
		"grace_time":5
	}`)
	if created.StatusCode != http.StatusCreated {
		t.Fatalf("create with timezone = %d %s", created.StatusCode, created.Body)
	}
	job := decodeJob(t, created.Body)
	if job.Timezone != "Europe/Ljubljana" {
		t.Fatalf("timezone = %q", job.Timezone)
	}
	loc, err := time.LoadLocation("Europe/Ljubljana")
	if err != nil {
		t.Fatal(err)
	}
	local := job.NextExpect.In(loc)
	if local.Hour() != 2 || local.Minute() != 0 {
		t.Fatalf("Ljubljana next_expect local = %s", local)
	}

	before := decodeJob(t, do(t, srv, http.MethodGet, "/api/jobs/"+job.ID, "").Body)
	edited := do(t, srv, http.MethodPut, "/api/jobs/"+job.ID, `{"timezone":"America/New_York"}`)
	if edited.StatusCode != http.StatusOK {
		t.Fatalf("edit timezone = %d %s", edited.StatusCode, edited.Body)
	}
	after := decodeJob(t, edited.Body)
	if after.Timezone != "America/New_York" {
		t.Fatalf("edited timezone = %q", after.Timezone)
	}
	if after.NextExpect.Equal(before.NextExpect) {
		t.Fatal("timezone edit left next_expect unchanged")
	}
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	nyLocal := after.NextExpect.In(ny)
	if nyLocal.Hour() != 2 || nyLocal.Minute() != 0 {
		t.Fatalf("New York next_expect local = %s", nyLocal)
	}
	if !after.LastPing.Equal(before.LastPing) {
		t.Fatal("timezone edit reset last_ping")
	}

	for _, body := range []string{
		`{"name":"bad-empty","schedule":"0 0 * * *","timezone":""}`,
		`{"name":"bad-space","schedule":"0 0 * * *","timezone":"   "}`,
		`{"name":"bad-name","schedule":"0 0 * * *","timezone":"Not/AZone"}`,
		`{"name":"bad-local","schedule":"0 0 * * *","timezone":"Local"}`,
	} {
		resp := do(t, srv, http.MethodPost, "/api/jobs", body)
		if resp.StatusCode != http.StatusBadRequest || strings.TrimSpace(resp.Body) != `Invalid timezone: use an IANA name such as Europe/Ljubljana` {
			t.Fatalf("invalid create %s = %d %q", body, resp.StatusCode, resp.Body)
		}
	}

	badEdit := do(t, srv, http.MethodPut, "/api/jobs/"+job.ID, `{"timezone":""}`)
	if badEdit.StatusCode != http.StatusBadRequest || strings.TrimSpace(badEdit.Body) != `Invalid timezone: use an IANA name such as Europe/Ljubljana` {
		t.Fatalf("empty timezone edit = %d %q", badEdit.StatusCode, badEdit.Body)
	}
	unchanged := decodeJob(t, do(t, srv, http.MethodGet, "/api/jobs/"+job.ID, "").Body)
	if unchanged.Timezone != "America/New_York" {
		t.Fatalf("invalid timezone edit saved %q", unchanged.Timezone)
	}
}

func TestHealthzReportsDatabase(t *testing.T) {
	srv := newBehaviorServer(t)
	resp := doAs(t, srv, "", http.MethodGet, "/healthz", "")
	if resp.StatusCode != http.StatusOK || strings.TrimSpace(resp.Body) != `{"status":"ok"}` {
		t.Fatalf("healthz = %d %q", resp.StatusCode, resp.Body)
	}
	if resp.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("content-type = %q", resp.Header.Get("Content-Type"))
	}
}

func TestPreflightUsesTheOriginAllowlist(t *testing.T) {
	t.Setenv("CORS_ORIGINS", "https://monitor.example.com")
	srv := newBehaviorServer(t)

	open := do(t, srv, http.MethodOptions, "/api/jobs", "")
	if open.StatusCode != http.StatusNoContent {
		t.Fatalf("options status = %d", open.StatusCode)
	}
	if open.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("origin without a request Origin = %q", open.Header.Get("Access-Control-Allow-Origin"))
	}

	req, err := http.NewRequest(http.MethodOptions, srv.URL+"/api/jobs", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", "https://evil.example")
	denied, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	denied.Body.Close()
	if denied.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("evil origin = %q", denied.Header.Get("Access-Control-Allow-Origin"))
	}

	req, err = http.NewRequest(http.MethodOptions, srv.URL+"/api/jobs", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", "https://monitor.example.com")
	allowed, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	allowed.Body.Close()
	if allowed.StatusCode != http.StatusNoContent {
		t.Fatalf("allowlisted preflight = %d", allowed.StatusCode)
	}
	if allowed.Header.Get("Access-Control-Allow-Origin") != "https://monitor.example.com" {
		t.Fatalf("origin = %q", allowed.Header.Get("Access-Control-Allow-Origin"))
	}
	if allowed.Header.Get("Access-Control-Allow-Credentials") != "true" {
		t.Fatal("allowlisted preflight omitted credentials")
	}
	if !strings.Contains(allowed.Header.Get("Access-Control-Allow-Methods"), "POST") {
		t.Fatalf("methods = %q", allowed.Header.Get("Access-Control-Allow-Methods"))
	}

	ping, err := http.NewRequest(http.MethodPost, srv.URL+"/api/ping/does-not-exist", nil)
	if err != nil {
		t.Fatal(err)
	}
	ping.Header.Set("Origin", "https://evil.example")
	pinged, err := http.DefaultClient.Do(ping)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(pinged.Body)
	pinged.Body.Close()
	if pinged.StatusCode != http.StatusNotFound || strings.TrimSpace(string(body)) != "Job not found" {
		t.Fatalf("ping from other origin = %d %q", pinged.StatusCode, body)
	}
	if pinged.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("ping ACAO = %q", pinged.Header.Get("Access-Control-Allow-Origin"))
	}
}

func TestJobDetailEventsPauseAndEdit(t *testing.T) {
	srv := newBehaviorServer(t)
	database, err := db.NewDatabase()
	if err != nil {
		t.Fatalf("connect test database: %v", err)
	}
	t.Cleanup(func() { database.Close() })

	created := do(t, srv, http.MethodPost, "/api/jobs", `{
		"name": "Nightly backup",
		"description": "Daily database backup",
		"schedule": "0 0 * * *",
		"grace_time": 15
	}`)
	if created.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d %s", created.StatusCode, created.Body)
	}
	job := decodeJob(t, do(t, srv, http.MethodGet, "/api/jobs/"+decodeJob(t, created.Body).ID, "").Body)

	empty := do(t, srv, http.MethodGet, "/api/jobs/"+job.ID+"/events", "")
	if empty.StatusCode != http.StatusOK || strings.TrimSpace(empty.Body) != "[]" {
		t.Fatalf("empty events = %d %q", empty.StatusCode, empty.Body)
	}

	unauthReq, err := http.NewRequest(http.MethodGet, srv.URL+"/api/jobs/"+job.ID+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	unauthResp, err := http.DefaultClient.Do(unauthReq)
	if err != nil {
		t.Fatal(err)
	}
	unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated events = %d", unauthResp.StatusCode)
	}

	missing := do(t, srv, http.MethodGet, "/api/jobs/does-not-exist/events", "")
	if missing.StatusCode != http.StatusNotFound || strings.TrimSpace(missing.Body) != "Job not found" {
		t.Fatalf("unknown events = %d %q", missing.StatusCode, missing.Body)
	}

	pinged := do(t, srv, http.MethodPost, "/api/ping/"+job.PingToken, "")
	if pinged.StatusCode != http.StatusOK {
		t.Fatalf("ping = %d %s", pinged.StatusCode, pinged.Body)
	}
	events := decodeEvents(t, do(t, srv, http.MethodGet, "/api/jobs/"+job.ID+"/events?limit=1", "").Body)
	if len(events) != 1 || events[0].Type != models.TypePing || events[0].JobID != job.ID {
		t.Fatalf("events = %+v", events)
	}

	beforePause := decodeJob(t, do(t, srv, http.MethodGet, "/api/jobs/"+job.ID, "").Body)
	paused := do(t, srv, http.MethodPut, "/api/jobs/"+job.ID, `{"status":"paused"}`)
	if paused.StatusCode != http.StatusOK {
		t.Fatalf("pause = %d %s", paused.StatusCode, paused.Body)
	}
	afterPause := decodeJob(t, paused.Body)
	if afterPause.Status != models.StatusPaused {
		t.Fatalf("status = %s", afterPause.Status)
	}
	if !afterPause.NextExpect.Equal(beforePause.NextExpect) || !afterPause.LastPing.Equal(beforePause.LastPing) {
		t.Fatalf("pause changed timing: next %s -> %s last %s -> %s", beforePause.NextExpect, afterPause.NextExpect, beforePause.LastPing, afterPause.LastPing)
	}

	if pinged := do(t, srv, http.MethodPost, "/api/ping/"+job.PingToken, ""); pinged.StatusCode != http.StatusOK {
		t.Fatalf("ping while paused = %d", pinged.StatusCode)
	}
	stillPaused := decodeJob(t, do(t, srv, http.MethodGet, "/api/jobs/"+job.ID, "").Body)
	if stillPaused.Status != models.StatusPaused {
		t.Fatalf("ping resumed the job: %s", stillPaused.Status)
	}

	stale := time.Now().UTC().Add(-48 * time.Hour)
	if _, err := database.GetDB().Exec(`UPDATE jobs SET next_expect = $1 WHERE id = $2`, stale, job.ID); err != nil {
		t.Fatalf("set stale next_expect: %v", err)
	}
	resumed := do(t, srv, http.MethodPut, "/api/jobs/"+job.ID, `{"status":"healthy"}`)
	if resumed.StatusCode != http.StatusOK {
		t.Fatalf("resume = %d %s", resumed.StatusCode, resumed.Body)
	}
	afterResume := decodeJob(t, resumed.Body)
	if afterResume.Status != models.StatusHealthy {
		t.Fatalf("status = %s", afterResume.Status)
	}
	if afterResume.NextExpect.Before(time.Now().UTC().Add(-2 * time.Second)) {
		t.Fatalf("resume left next_expect in the past: %s", afterResume.NextExpect)
	}
	if afterResume.LastPing.Before(stillPaused.LastPing) {
		t.Fatal("resume moved last_ping backwards")
	}

	edited := do(t, srv, http.MethodPut, "/api/jobs/"+job.ID, `{
		"name": "Morning backup",
		"description": "",
		"schedule": "0 12 * * *",
		"grace_time": 20
	}`)
	if edited.StatusCode != http.StatusOK {
		t.Fatalf("edit = %d %s", edited.StatusCode, edited.Body)
	}
	afterEdit := decodeJob(t, edited.Body)
	if afterEdit.Name != "Morning backup" || afterEdit.Description != "" || afterEdit.Schedule != "0 12 * * *" || afterEdit.GraceTime != 20 {
		t.Fatalf("edit = %+v", afterEdit)
	}
	if afterEdit.NextExpect.Equal(afterResume.NextExpect) {
		t.Fatal("schedule edit left next_expect unchanged")
	}

	badStatus := do(t, srv, http.MethodPut, "/api/jobs/"+job.ID, `{"status":"asleep"}`)
	if badStatus.StatusCode != http.StatusBadRequest || strings.TrimSpace(badStatus.Body) != "Invalid status" {
		t.Fatalf("bad status = %d %q", badStatus.StatusCode, badStatus.Body)
	}
	if decodeJob(t, do(t, srv, http.MethodGet, "/api/jobs/"+job.ID, "").Body).Status != models.StatusHealthy {
		t.Fatal("invalid status was saved")
	}

	badGrace := do(t, srv, http.MethodPut, "/api/jobs/"+job.ID, `{"grace_time":0}`)
	if badGrace.StatusCode != http.StatusBadRequest || strings.TrimSpace(badGrace.Body) != "Grace time must be positive" {
		t.Fatalf("bad grace = %d %q", badGrace.StatusCode, badGrace.Body)
	}

	forced := do(t, srv, http.MethodPut, "/api/jobs/"+job.ID, `{"status":"missing"}`)
	if forced.StatusCode != http.StatusBadRequest || strings.TrimSpace(forced.Body) != "Invalid status" {
		t.Fatalf("force missing = %d %q", forced.StatusCode, forced.Body)
	}
	if decodeJob(t, do(t, srv, http.MethodGet, "/api/jobs/"+job.ID, "").Body).Status != models.StatusHealthy {
		t.Fatal("client marked the job missing")
	}
}

func TestOtherUsersJobLooksMissing(t *testing.T) {
	srv := newBehaviorServer(t)
	database, err := db.NewDatabase()
	if err != nil {
		t.Fatalf("connect test database: %v", err)
	}
	t.Cleanup(func() { database.Close() })

	if _, err := database.GetDB().Exec(`
		INSERT INTO users (id, email, name, password_hash, created_at, updated_at)
		VALUES ('other-user', 'other@example.com', 'Other', 'x', NOW(), NOW())
		ON CONFLICT (id) DO NOTHING
	`); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	other := &models.Job{
		Name:       "Someone else",
		Schedule:   "0 0 * * *",
		GraceTime:  5,
		Status:     models.StatusHealthy,
		LastPing:   time.Now().UTC(),
		NextExpect: time.Now().UTC().Add(time.Hour),
		UserID:     "other-user",
	}
	if err := database.CreateJob(other); err != nil {
		t.Fatalf("create other job: %v", err)
	}

	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/jobs/" + other.ID, ""},
		{http.MethodGet, "/api/jobs/" + other.ID + "/events", ""},
		{http.MethodPut, "/api/jobs/" + other.ID, `{"name":"taken"}`},
		{http.MethodDelete, "/api/jobs/" + other.ID, ""},
	} {
		resp := do(t, srv, tc.method, tc.path, tc.body)
		if resp.StatusCode != http.StatusNotFound || strings.TrimSpace(resp.Body) != "Job not found" {
			t.Fatalf("%s %s = %d %q", tc.method, tc.path, resp.StatusCode, resp.Body)
		}
	}

	stillThere, err := database.GetJob(other.ID)
	if err != nil || stillThere == nil || stillThere.Name != "Someone else" {
		t.Fatalf("other job changed: %+v %v", stillThere, err)
	}

	pinged := do(t, srv, http.MethodPost, "/api/ping/"+other.PingToken, "")
	if pinged.StatusCode != http.StatusOK || pinged.Body != `{"status":"ok"}` {
		t.Fatalf("ping other job = %d %q", pinged.StatusCode, pinged.Body)
	}
}

func TestRotatePingToken(t *testing.T) {
	srv := newBehaviorServer(t)
	created := do(t, srv, http.MethodPost, "/api/jobs", `{"name":"Rotate me","schedule":"0 0 * * *","grace_time":5}`)
	if created.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d %s", created.StatusCode, created.Body)
	}
	job := decodeJob(t, created.Body)
	if pinged := do(t, srv, http.MethodPost, "/api/ping/"+job.PingToken, ""); pinged.StatusCode != http.StatusOK {
		t.Fatalf("ping before rotate = %d %s", pinged.StatusCode, pinged.Body)
	}

	rotated := do(t, srv, http.MethodPost, "/api/jobs/"+job.ID+"/rotate-ping", "")
	if rotated.StatusCode != http.StatusOK {
		t.Fatalf("rotate = %d %s", rotated.StatusCode, rotated.Body)
	}
	next := decodeJob(t, rotated.Body)
	if next.ID != job.ID || next.PingToken == "" || next.PingToken == job.PingToken {
		t.Fatalf("rotated job = %+v", next)
	}
	old := do(t, srv, http.MethodPost, "/api/ping/"+job.PingToken, "")
	if old.StatusCode != http.StatusNotFound || strings.TrimSpace(old.Body) != "Job not found" {
		t.Fatalf("old ping = %d %q", old.StatusCode, old.Body)
	}
	if pinged := do(t, srv, http.MethodPost, "/api/ping/"+next.PingToken, ""); pinged.StatusCode != http.StatusOK {
		t.Fatalf("new ping = %d %s", pinged.StatusCode, pinged.Body)
	}

	other := doAs(t, srv, "", http.MethodPost, "/api/register", `{
		"email": "rotate-other@example.com",
		"password": "other-pass",
		"name": "Other"
	}`)
	if other.StatusCode != http.StatusCreated {
		t.Fatalf("register = %d %s", other.StatusCode, other.Body)
	}
	var session struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal([]byte(other.Body), &session); err != nil {
		t.Fatal(err)
	}
	denied := doAs(t, srv, session.Token, http.MethodPost, "/api/jobs/"+job.ID+"/rotate-ping", "")
	if denied.StatusCode != http.StatusNotFound || strings.TrimSpace(denied.Body) != "Job not found" {
		t.Fatalf("other rotate = %d %q", denied.StatusCode, denied.Body)
	}
	still := decodeJob(t, do(t, srv, http.MethodGet, "/api/jobs/"+job.ID, "").Body)
	if still.PingToken != next.PingToken {
		t.Fatalf("other user changed token %q -> %q", next.PingToken, still.PingToken)
	}
}

func TestPingRateLimit(t *testing.T) {
	restore := setLimits(t, 100, 2, 120, 20)
	t.Cleanup(restore)

	srv := newBehaviorServer(t)
	create := func(name string) models.Job {
		t.Helper()
		resp := do(t, srv, http.MethodPost, "/api/jobs", `{"name":"`+name+`","schedule":"0 0 * * *","grace_time":5}`)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create %s = %d %s", name, resp.StatusCode, resp.Body)
		}
		return decodeJob(t, resp.Body)
	}
	first := create("Limited")
	second := create("Other cron")
	for i := 0; i < 2; i++ {
		pinged := do(t, srv, http.MethodPost, "/api/ping/"+first.PingToken, "")
		if pinged.StatusCode != http.StatusOK {
			t.Fatalf("ping %d = %d %s", i, pinged.StatusCode, pinged.Body)
		}
	}
	limited := do(t, srv, http.MethodPost, "/api/ping/"+first.PingToken, "")
	if limited.StatusCode != http.StatusTooManyRequests || strings.TrimSpace(limited.Body) != "Too Many Requests" {
		t.Fatalf("limited ping = %d %q", limited.StatusCode, limited.Body)
	}
	if limited.Header.Get("Retry-After") != "60" {
		t.Fatalf("Retry-After = %q", limited.Header.Get("Retry-After"))
	}
	other := do(t, srv, http.MethodPost, "/api/ping/"+second.PingToken, "")
	if other.StatusCode != http.StatusOK {
		t.Fatalf("second job ping = %d %s", other.StatusCode, other.Body)
	}
	health := do(t, srv, http.MethodGet, "/healthz", "")
	if health.StatusCode != http.StatusOK {
		t.Fatalf("healthz = %d %s", health.StatusCode, health.Body)
	}
}

func TestAccounts(t *testing.T) {
	srv := newBehaviorServer(t)

	me := do(t, srv, http.MethodGet, "/api/me", "")
	if me.StatusCode != http.StatusOK {
		t.Fatalf("me = %d %s", me.StatusCode, me.Body)
	}
	if strings.Contains(me.Body, "password") {
		t.Fatalf("password leaked: %s", me.Body)
	}
	var profile struct {
		ID    string `json:"id"`
		Email string `json:"email"`
		Name  string `json:"name"`
	}
	if err := json.Unmarshal([]byte(me.Body), &profile); err != nil {
		t.Fatal(err)
	}
	if profile.ID != behaviorUserID || profile.Email != "behavior@example.com" || profile.Name != "Behavior" {
		t.Fatalf("profile = %+v", profile)
	}

	registered := doAs(t, srv, "", http.MethodPost, "/api/register", `{
		"email": "Cookie@example.com",
		"password": "cookie-pass",
		"name": "Cookie"
	}`)
	cookies := (&http.Response{Header: registered.Header}).Cookies()
	if registered.StatusCode != http.StatusCreated {
		t.Fatalf("register = %d %s", registered.StatusCode, registered.Body)
	}
	var session struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal([]byte(registered.Body), &session); err != nil {
		t.Fatal(err)
	}
	var sessionCookie *http.Cookie
	for _, cookie := range cookies {
		if cookie.Name == "opensentry_session" {
			sessionCookie = cookie
		}
	}
	if sessionCookie == nil || sessionCookie.Value == "" || !sessionCookie.HttpOnly {
		t.Fatalf("session cookie = %+v", cookies)
	}
	if sessionCookie.Value != session.Token {
		t.Fatal("cookie and json token differ")
	}

	cookieMe, err := http.NewRequest(http.MethodGet, srv.URL+"/api/me", nil)
	if err != nil {
		t.Fatal(err)
	}
	cookieMe.AddCookie(sessionCookie)
	cookieResp, err := http.DefaultClient.Do(cookieMe)
	if err != nil {
		t.Fatal(err)
	}
	cookieBody, _ := io.ReadAll(cookieResp.Body)
	cookieResp.Body.Close()
	if cookieResp.StatusCode != http.StatusOK || !strings.Contains(string(cookieBody), "cookie@example.com") {
		t.Fatalf("cookie me = %d %s", cookieResp.StatusCode, cookieBody)
	}

	wrong := doAs(t, srv, "", http.MethodPost, "/api/login", `{
		"email": "behavior@example.com",
		"password": "not-the-password"
	}`)
	unknown := doAs(t, srv, "", http.MethodPost, "/api/login", `{
		"email": "nobody@example.com",
		"password": "behavior-pass"
	}`)
	if wrong.StatusCode != http.StatusUnauthorized || unknown.StatusCode != http.StatusUnauthorized {
		t.Fatalf("login failures = %d %d", wrong.StatusCode, unknown.StatusCode)
	}
	if strings.TrimSpace(wrong.Body) != "Invalid email or password" || wrong.Body != unknown.Body {
		t.Fatalf("login errors differ: %q vs %q", wrong.Body, unknown.Body)
	}

	duplicate := doAs(t, srv, "", http.MethodPost, "/api/register", `{
		"email": "behavior@example.com",
		"password": "behavior-pass",
		"name": "Again"
	}`)
	if duplicate.StatusCode != http.StatusConflict || strings.TrimSpace(duplicate.Body) != "Email already registered" {
		t.Fatalf("duplicate = %d %q", duplicate.StatusCode, duplicate.Body)
	}

	short := doAs(t, srv, "", http.MethodPost, "/api/register", `{
		"email": "short@example.com",
		"password": "short",
		"name": "Short"
	}`)
	if short.StatusCode != http.StatusBadRequest || strings.TrimSpace(short.Body) != "Password must be at least 8 characters" {
		t.Fatalf("short password = %d %q", short.StatusCode, short.Body)
	}

	stale := doAs(t, srv, "not-a-real-session", http.MethodPost, "/api/logout", "")
	if stale.StatusCode != http.StatusNoContent || !sessionCookieCleared(stale.Header) {
		t.Fatalf("stale logout = %d cookies %v", stale.StatusCode, stale.Header.Values("Set-Cookie"))
	}
	if do(t, srv, http.MethodGet, "/api/me", "").StatusCode != http.StatusOK {
		t.Fatal("stale logout removed the real session")
	}

	loggedOut := do(t, srv, http.MethodPost, "/api/logout", "")
	if loggedOut.StatusCode != http.StatusNoContent || !sessionCookieCleared(loggedOut.Header) {
		t.Fatalf("logout = %d cookies %v body %s", loggedOut.StatusCode, loggedOut.Header.Values("Set-Cookie"), loggedOut.Body)
	}
	afterLogout := do(t, srv, http.MethodGet, "/api/me", "")
	if afterLogout.StatusCode != http.StatusUnauthorized {
		t.Fatalf("me after logout = %d %s", afterLogout.StatusCode, afterLogout.Body)
	}

	loggedIn := doAs(t, srv, "", http.MethodPost, "/api/login", `{
		"email": " Behavior@Example.com ",
		"password": "behavior-pass"
	}`)
	if loggedIn.StatusCode != http.StatusOK {
		t.Fatalf("login = %d %s", loggedIn.StatusCode, loggedIn.Body)
	}
	var logged struct {
		Token string `json:"token"`
		User  struct {
			ID string `json:"id"`
		} `json:"user"`
	}
	if err := json.Unmarshal([]byte(loggedIn.Body), &logged); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(loggedIn.Body, "password") || logged.User.ID != behaviorUserID || logged.Token == "" {
		t.Fatalf("login payload = %s", loggedIn.Body)
	}
	behaviorToken = logged.Token

	created := do(t, srv, http.MethodPost, "/api/jobs", `{
		"name": "Mine",
		"schedule": "0 0 * * *",
		"grace_time": 5
	}`)
	if created.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d %s", created.StatusCode, created.Body)
	}
	job := decodeJob(t, created.Body)

	other := doAs(t, srv, "", http.MethodPost, "/api/register", `{
		"email": "second@example.com",
		"password": "second-pass",
		"name": "Second"
	}`)
	if other.StatusCode != http.StatusCreated {
		t.Fatalf("second register = %d %s", other.StatusCode, other.Body)
	}
	var otherSession struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal([]byte(other.Body), &otherSession); err != nil {
		t.Fatal(err)
	}
	otherList := doAs(t, srv, otherSession.Token, http.MethodGet, "/api/jobs", "")
	if strings.TrimSpace(otherList.Body) != "[]" {
		t.Fatalf("second user list = %s", otherList.Body)
	}
	otherGet := doAs(t, srv, otherSession.Token, http.MethodGet, "/api/jobs/"+job.ID, "")
	if otherGet.StatusCode != http.StatusNotFound {
		t.Fatalf("second user get = %d %s", otherGet.StatusCode, otherGet.Body)
	}
	ownList := do(t, srv, http.MethodGet, "/api/jobs", "")
	jobs := decodeJobs(t, ownList.Body)
	if len(jobs) != 1 || jobs[0].ID != job.ID {
		t.Fatalf("owner list = %+v", jobs)
	}
}

func TestPingStartFailAndBody(t *testing.T) {
	srv := newBehaviorServer(t)
	created := do(t, srv, http.MethodPost, "/api/jobs", `{
		"name": "Nightly backup",
		"schedule": "0 0 * * *",
		"grace_time": 15
	}`)
	if created.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d %s", created.StatusCode, created.Body)
	}
	job := decodeJob(t, created.Body)
	before := decodeJob(t, do(t, srv, http.MethodGet, "/api/jobs/"+job.ID, "").Body)

	started := do(t, srv, http.MethodPost, "/api/ping/"+job.PingToken+"/start", "boot log\n")
	if started.StatusCode != http.StatusOK || started.Body != `{"status":"ok"}` {
		t.Fatalf("start = %d %q", started.StatusCode, started.Body)
	}
	afterStart := decodeJob(t, do(t, srv, http.MethodGet, "/api/jobs/"+job.ID, "").Body)
	if afterStart.StartedAt == nil {
		t.Fatal("start did not set started_at")
	}
	if afterStart.LastBody != "boot log\n" {
		t.Fatalf("last_body = %q", afterStart.LastBody)
	}
	if afterStart.Status != models.StatusHealthy {
		t.Fatalf("start changed status to %s", afterStart.Status)
	}
	if !afterStart.NextExpect.Equal(before.NextExpect) || !afterStart.LastPing.Equal(before.LastPing) {
		t.Fatalf("start moved the schedule or last ping: next %s -> %s last %s -> %s", before.NextExpect, afterStart.NextExpect, before.LastPing, afterStart.LastPing)
	}

	finished := do(t, srv, http.MethodPost, "/api/ping/"+job.PingToken, "done\n")
	if finished.StatusCode != http.StatusOK || finished.Body != `{"status":"ok"}` {
		t.Fatalf("success = %d %q", finished.StatusCode, finished.Body)
	}
	afterSuccess := decodeJob(t, do(t, srv, http.MethodGet, "/api/jobs/"+job.ID, "").Body)
	if afterSuccess.StartedAt != nil {
		t.Fatal("success left the run in progress")
	}
	if afterSuccess.LastDurationMs == nil || *afterSuccess.LastDurationMs < 0 {
		t.Fatalf("last_duration_ms = %v", afterSuccess.LastDurationMs)
	}
	if afterSuccess.LastBody != "done\n" {
		t.Fatalf("last_body after success = %q", afterSuccess.LastBody)
	}
	events := decodeEvents(t, do(t, srv, http.MethodGet, "/api/jobs/"+job.ID+"/events?limit=100", "").Body)
	if len(events) < 2 || events[0].Type != models.TypePing || events[1].Type != models.TypeStart {
		t.Fatalf("events = %+v", events)
	}
	var pingData struct {
		Body       string `json:"body"`
		DurationMs *int64 `json:"duration_ms"`
	}
	if err := json.Unmarshal([]byte(events[0].Data), &pingData); err != nil {
		t.Fatal(err)
	}
	if pingData.Body != "done\n" || pingData.DurationMs == nil {
		t.Fatalf("ping data = %+v", pingData)
	}
	if countNotifications(t, job.ID) != 0 {
		t.Fatal("start or success sent an alert")
	}

	failed := do(t, srv, http.MethodPost, "/api/ping/"+job.PingToken+"/fail", "boom")
	if failed.StatusCode != http.StatusOK {
		t.Fatalf("fail = %d %s", failed.StatusCode, failed.Body)
	}
	afterFail := decodeJob(t, do(t, srv, http.MethodGet, "/api/jobs/"+job.ID, "").Body)
	if afterFail.Status != models.StatusMissing || afterFail.LastBody != "boom" {
		t.Fatalf("after fail = %s %q", afterFail.Status, afterFail.LastBody)
	}
	if messages := notificationMessages(t, job.ID); len(messages) != 1 || messages[0] != "Job 'Nightly backup' reported a failure" {
		t.Fatalf("alerts = %v", messages)
	}
	again := do(t, srv, http.MethodPost, "/api/ping/"+job.PingToken+"/fail", "again")
	if again.StatusCode != http.StatusOK {
		t.Fatalf("second fail = %d", again.StatusCode)
	}
	if decodeJob(t, do(t, srv, http.MethodGet, "/api/jobs/"+job.ID, "").Body).Status != models.StatusMissing {
		t.Fatal("second fail cleared missing")
	}
	if len(notificationMessages(t, job.ID)) != 1 {
		t.Fatal("second fail sent another alert")
	}

	recovered := do(t, srv, http.MethodPost, "/api/ping/"+job.PingToken, "")
	if recovered.StatusCode != http.StatusOK {
		t.Fatalf("recovery = %d", recovered.StatusCode)
	}
	afterRecovery := decodeJob(t, do(t, srv, http.MethodGet, "/api/jobs/"+job.ID, "").Body)
	if afterRecovery.Status != models.StatusHealthy {
		t.Fatalf("status after recovery = %s", afterRecovery.Status)
	}
	if afterRecovery.LastBody != "again" {
		t.Fatalf("empty success cleared last body: %q", afterRecovery.LastBody)
	}
	recoveryEvents := decodeEvents(t, do(t, srv, http.MethodGet, "/api/jobs/"+job.ID+"/events?limit=1", "").Body)
	if len(recoveryEvents) != 1 || recoveryEvents[0].Type != models.TypeRecovery {
		t.Fatalf("recovery event = %+v", recoveryEvents)
	}
	if len(notificationMessages(t, job.ID)) != 2 {
		t.Fatal("recovery did not alert")
	}

	paused := do(t, srv, http.MethodPut, "/api/jobs/"+job.ID, `{"status":"paused"}`)
	if paused.StatusCode != http.StatusOK {
		t.Fatalf("pause = %d %s", paused.StatusCode, paused.Body)
	}
	pausedFail := do(t, srv, http.MethodPost, "/api/ping/"+job.PingToken+"/fail", "paused-fail")
	if pausedFail.StatusCode != http.StatusOK {
		t.Fatalf("paused fail = %d", pausedFail.StatusCode)
	}
	afterPaused := decodeJob(t, do(t, srv, http.MethodGet, "/api/jobs/"+job.ID, "").Body)
	if afterPaused.Status != models.StatusPaused || afterPaused.LastBody != "paused-fail" {
		t.Fatalf("paused fail = %s %q", afterPaused.Status, afterPaused.LastBody)
	}
	if len(notificationMessages(t, job.ID)) != 2 {
		t.Fatal("fail while paused sent an alert")
	}

	byID := do(t, srv, http.MethodPost, "/api/ping/"+job.ID+"/start", "")
	if byID.StatusCode != http.StatusNotFound || strings.TrimSpace(byID.Body) != "Job not found" {
		t.Fatalf("start by job id = %d %q", byID.StatusCode, byID.Body)
	}
	unknown := do(t, srv, http.MethodPost, "/api/ping/does-not-exist/fail", "")
	if unknown.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown fail = %d", unknown.StatusCode)
	}

	big := do(t, srv, http.MethodPost, "/api/ping/"+job.PingToken, strings.Repeat("y", 64*1024+80))
	if big.StatusCode != http.StatusOK {
		t.Fatalf("big ping = %d", big.StatusCode)
	}
	capped := decodeJob(t, do(t, srv, http.MethodGet, "/api/jobs/"+job.ID, "").Body)
	if len(capped.LastBody) != 64*1024 {
		t.Fatalf("capped body length = %d", len(capped.LastBody))
	}
	bigEvents := decodeEvents(t, do(t, srv, http.MethodGet, "/api/jobs/"+job.ID+"/events?limit=1", "").Body)
	var bigData struct {
		Truncated bool `json:"truncated"`
	}
	if err := json.Unmarshal([]byte(bigEvents[0].Data), &bigData); err != nil || !bigData.Truncated {
		t.Fatalf("truncated data = %s %v", bigEvents[0].Data[:40], err)
	}

	for i := 0; i < 21; i++ {
		resp := do(t, srv, http.MethodPost, "/api/ping/"+job.PingToken, fmt.Sprintf("log-%d", i))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("log %d = %d", i, resp.StatusCode)
		}
	}
	latest := decodeJob(t, do(t, srv, http.MethodGet, "/api/jobs/"+job.ID, "").Body)
	if latest.LastBody != "log-20" {
		t.Fatalf("last body = %q", latest.LastBody)
	}
	kept := 0
	for _, event := range decodeEvents(t, do(t, srv, http.MethodGet, "/api/jobs/"+job.ID+"/events?limit=100", "").Body) {
		if strings.Contains(event.Data, `"body"`) {
			kept++
		}
		if strings.Contains(event.Data, "boot log") {
			t.Fatal("oldest body was retained")
		}
	}
	if kept != 20 {
		t.Fatalf("events with a body = %d, want 20", kept)
	}
}

func TestWorkspacesInviteAndExport(t *testing.T) {
	srv := newBehaviorServer(t)
	created := do(t, srv, http.MethodPost, "/api/jobs", `{"name":"Shared backup","schedule":"0 0 * * *","grace_time":5}`)
	if created.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d %s", created.StatusCode, created.Body)
	}
	job := decodeJob(t, created.Body)

	listed := do(t, srv, http.MethodGet, "/api/workspaces", "")
	if listed.StatusCode != http.StatusOK {
		t.Fatalf("workspaces = %d %s", listed.StatusCode, listed.Body)
	}
	var workspaces []models.Workspace
	if err := json.Unmarshal([]byte(listed.Body), &workspaces); err != nil {
		t.Fatal(err)
	}
	if len(workspaces) != 1 || workspaces[0].Role != models.RoleAdmin || !workspaces[0].Active {
		t.Fatalf("workspaces = %+v", workspaces)
	}
	if job.WorkspaceID != workspaces[0].ID {
		t.Fatalf("job workspace = %q, active = %q", job.WorkspaceID, workspaces[0].ID)
	}
	wsID := workspaces[0].ID

	existing := registerSession(t, srv, "existing@example.com", "Existing")
	if strings.TrimSpace(doAs(t, srv, existing.token, http.MethodGet, "/api/jobs", "").Body) != "[]" {
		t.Fatal("existing user saw jobs before an invite")
	}

	invited := do(t, srv, http.MethodPost, "/api/workspaces/"+wsID+"/invites", `{"email":"existing@example.com","role":"member"}`)
	if invited.StatusCode != http.StatusCreated {
		t.Fatalf("invite existing = %d %s", invited.StatusCode, invited.Body)
	}
	var invite models.WorkspaceInvite
	if err := json.Unmarshal([]byte(invited.Body), &invite); err != nil || invite.Token == "" {
		t.Fatalf("invite = %s %v", invited.Body, err)
	}
	if strings.TrimSpace(doAs(t, srv, existing.token, http.MethodGet, "/api/jobs", "").Body) != "[]" {
		t.Fatal("existing user saw the job before accepting")
	}
	preview := doAs(t, srv, "", http.MethodGet, "/api/invites/"+invite.Token, "")
	if preview.StatusCode != http.StatusOK {
		t.Fatalf("preview = %d %s", preview.StatusCode, preview.Body)
	}
	var previewBody map[string]any
	if err := json.Unmarshal([]byte(preview.Body), &previewBody); err != nil {
		t.Fatal(err)
	}
	name, _ := previewBody["workspace_name"].(string)
	if previewBody["email"] != "existing@example.com" || previewBody["role"] != "member" || name == "" {
		t.Fatalf("preview = %+v", previewBody)
	}
	if _, ok := previewBody["token"]; ok {
		t.Fatalf("preview included the token: %+v", previewBody)
	}
	if _, ok := previewBody["workspace_id"]; ok || previewBody["id"] != nil {
		t.Fatalf("preview included ids: %+v", previewBody)
	}
	unknown := doAs(t, srv, "", http.MethodGet, "/api/invites/not-a-token", "")
	if unknown.StatusCode != http.StatusNotFound || strings.TrimSpace(unknown.Body) != "Invite not found" {
		t.Fatalf("unknown invite = %d %q", unknown.StatusCode, unknown.Body)
	}
	anonList := doAs(t, srv, "", http.MethodGet, "/api/invites", "")
	if anonList.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous invite list = %d %s", anonList.StatusCode, anonList.Body)
	}
	outsider := registerSession(t, srv, "outsider@example.com", "Outsider")
	peek := doAs(t, srv, outsider.token, http.MethodGet, "/api/invites?email="+invite.Email, `{"email":"`+invite.Email+`"}`)
	if peek.StatusCode != http.StatusOK || strings.TrimSpace(peek.Body) != "[]" {
		t.Fatalf("other user's invites = %d %q", peek.StatusCode, peek.Body)
	}
	own := doAs(t, srv, existing.token, http.MethodGet, "/api/invites?email=outsider@example.com", `{"email":"outsider@example.com"}`)
	if own.StatusCode != http.StatusOK || !strings.Contains(own.Body, invite.Token) {
		t.Fatalf("own invites = %d %s", own.StatusCode, own.Body)
	}
	mismatch := doAs(t, srv, outsider.token, http.MethodPost, "/api/workspaces/invites/"+invite.Token+"/accept", "")
	if mismatch.StatusCode != http.StatusForbidden || strings.TrimSpace(mismatch.Body) != "This invite is for a different email" {
		t.Fatalf("wrong email = %d %q", mismatch.StatusCode, mismatch.Body)
	}
	accepted := doAs(t, srv, existing.token, http.MethodPost, "/api/workspaces/invites/"+invite.Token+"/accept", "")
	if accepted.StatusCode != http.StatusOK {
		t.Fatalf("accept = %d %s", accepted.StatusCode, accepted.Body)
	}
	used := doAs(t, srv, "", http.MethodGet, "/api/invites/"+invite.Token, "")
	if used.StatusCode != http.StatusNotFound || strings.TrimSpace(used.Body) != "Invite not found" {
		t.Fatalf("accepted preview = %d %q", used.StatusCode, used.Body)
	}
	shared := decodeJobs(t, doAs(t, srv, existing.token, http.MethodGet, "/api/jobs", "").Body)
	if len(shared) != 1 || shared[0].ID != job.ID {
		t.Fatalf("accepted list = %+v", shared)
	}
	var memberships []models.Workspace
	if err := json.Unmarshal([]byte(doAs(t, srv, existing.token, http.MethodGet, "/api/workspaces", "").Body), &memberships); err != nil {
		t.Fatal(err)
	}
	personalID := ""
	for _, membership := range memberships {
		if membership.ID != wsID {
			personalID = membership.ID
		}
	}
	if personalID == "" {
		t.Fatal("accepted user has no personal workspace")
	}
	switched := doAs(t, srv, existing.token, http.MethodPost, "/api/workspaces/"+personalID+"/switch", "")
	if switched.StatusCode != http.StatusOK {
		t.Fatalf("switch = %d %s", switched.StatusCode, switched.Body)
	}
	var active models.Workspace
	if err := json.Unmarshal([]byte(switched.Body), &active); err != nil {
		t.Fatal(err)
	}
	if active.ID != personalID || !active.Active || active.Role != models.RoleAdmin {
		t.Fatalf("switched = %+v", active)
	}
	if strings.TrimSpace(doAs(t, srv, existing.token, http.MethodGet, "/api/jobs", "").Body) != "[]" {
		t.Fatal("personal workspace still shows the shared job")
	}
	back := doAs(t, srv, existing.token, http.MethodPost, "/api/workspaces/"+wsID+"/switch", "")
	if back.StatusCode != http.StatusOK {
		t.Fatalf("switch back = %d %s", back.StatusCode, back.Body)
	}
	shared = decodeJobs(t, doAs(t, srv, existing.token, http.MethodGet, "/api/jobs", "").Body)
	if len(shared) != 1 || shared[0].ID != job.ID {
		t.Fatalf("list after switch back = %+v", shared)
	}
	denied := doAs(t, srv, outsider.token, http.MethodPost, "/api/workspaces/"+wsID+"/switch", "")
	if denied.StatusCode != http.StatusNotFound || strings.TrimSpace(denied.Body) != "Workspace not found" {
		t.Fatalf("outsider switch = %d %q", denied.StatusCode, denied.Body)
	}
	again := doAs(t, srv, existing.token, http.MethodPost, "/api/workspaces/invites/"+invite.Token+"/accept", "")
	if again.StatusCode != http.StatusOK {
		t.Fatalf("re-accept = %d %s", again.StatusCode, again.Body)
	}

	pendingNew := do(t, srv, http.MethodPost, "/api/workspaces/"+wsID+"/invites", `{"email":"newcomer@example.com"}`)
	if pendingNew.StatusCode != http.StatusCreated {
		t.Fatalf("invite newcomer = %d %s", pendingNew.StatusCode, pendingNew.Body)
	}
	newcomer := registerSession(t, srv, "newcomer@example.com", "Newcomer")
	auto := decodeJobs(t, doAs(t, srv, newcomer.token, http.MethodGet, "/api/jobs", "").Body)
	if len(auto) != 1 || auto[0].ID != job.ID {
		t.Fatalf("register-after-invite list = %+v", auto)
	}
	forbidden := doAs(t, srv, newcomer.token, http.MethodPost, "/api/workspaces/"+wsID+"/invites", `{"email":"other@example.com"}`)
	if forbidden.StatusCode != http.StatusForbidden || strings.TrimSpace(forbidden.Body) != "Admin role required" {
		t.Fatalf("member invite = %d %q", forbidden.StatusCode, forbidden.Body)
	}

	badRole := do(t, srv, http.MethodPost, "/api/workspaces/"+wsID+"/invites", `{"email":"bad-role@example.com","role":"owner"}`)
	if badRole.StatusCode != http.StatusBadRequest || strings.TrimSpace(badRole.Body) != "role must be admin or member" {
		t.Fatalf("bad role = %d %q", badRole.StatusCode, badRole.Body)
	}
	demote := do(t, srv, http.MethodPut, "/api/workspaces/"+wsID+"/members/"+behaviorUserID, `{"role":"member"}`)
	if demote.StatusCode != http.StatusBadRequest || strings.TrimSpace(demote.Body) != "A workspace needs an admin" {
		t.Fatalf("demote last admin = %d %q", demote.StatusCode, demote.Body)
	}
	duplicate := do(t, srv, http.MethodPost, "/api/workspaces/"+wsID+"/invites", `{"email":"existing@example.com"}`)
	if duplicate.StatusCode != http.StatusConflict || strings.TrimSpace(duplicate.Body) != "Already a member" {
		t.Fatalf("duplicate = %d %q", duplicate.StatusCode, duplicate.Body)
	}

	foreign := doAs(t, srv, outsider.token, http.MethodGet, "/api/workspaces/"+wsID+"/export?from=2026-10-01T00:00:00Z&to=2026-10-02T00:00:00Z", "")
	if foreign.StatusCode != http.StatusNotFound || strings.TrimSpace(foreign.Body) != "Workspace not found" {
		t.Fatalf("outsider export = %d %q", foreign.StatusCode, foreign.Body)
	}
	inverted := do(t, srv, http.MethodGet, "/api/workspaces/"+wsID+"/export?from=2026-10-02T00:00:00Z&to=2026-10-01T00:00:00Z", "")
	if inverted.StatusCode != http.StatusBadRequest || strings.TrimSpace(inverted.Body) != "from must be before to" {
		t.Fatalf("inverted = %d %q", inverted.StatusCode, inverted.Body)
	}

	pinged := do(t, srv, http.MethodPost, "/api/ping/"+job.PingToken, "shared log")
	if pinged.StatusCode != http.StatusOK {
		t.Fatalf("ping = %d %s", pinged.StatusCode, pinged.Body)
	}
	from := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	to := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	exported := do(t, srv, http.MethodGet, "/api/workspaces/"+wsID+"/export?from="+from+"&to="+to, "")
	if exported.StatusCode != http.StatusOK {
		t.Fatalf("export = %d %s", exported.StatusCode, exported.Body)
	}
	var audit db.WorkspaceExport
	if err := json.Unmarshal([]byte(exported.Body), &audit); err != nil {
		t.Fatal(err)
	}
	if audit.Truncated || len(audit.Events) == 0 || audit.Events[0].Type != "ping" || audit.Events[0].JobName != "Shared backup" {
		t.Fatalf("export = %+v", audit)
	}
	csvBody := do(t, srv, http.MethodGet, "/api/workspaces/"+wsID+"/export?format=csv&from="+from+"&to="+to, "")
	if csvBody.StatusCode != http.StatusOK || !strings.Contains(csvBody.Body, "event") || !strings.Contains(csvBody.Body, "Shared backup") {
		t.Fatalf("csv = %d %q", csvBody.StatusCode, csvBody.Body)
	}

	removed := do(t, srv, http.MethodDelete, "/api/workspaces/"+wsID+"/members/"+existing.id, "")
	if removed.StatusCode != http.StatusNoContent {
		t.Fatalf("remove = %d %s", removed.StatusCode, removed.Body)
	}
	after := decodeJobs(t, doAs(t, srv, existing.token, http.MethodGet, "/api/jobs", "").Body)
	for _, item := range after {
		if item.ID == job.ID {
			t.Fatal("removed member still sees the job")
		}
	}
	missing := doAs(t, srv, existing.token, http.MethodGet, "/api/jobs/"+job.ID, "")
	if missing.StatusCode != http.StatusNotFound {
		t.Fatalf("removed get = %d %s", missing.StatusCode, missing.Body)
	}
}

type session struct {
	token string
	id    string
}

func registerSession(t *testing.T, srv *httptest.Server, email, name string) session {
	t.Helper()
	resp := doAs(t, srv, "", http.MethodPost, "/api/register", fmt.Sprintf(`{"email":%q,"password":"behavior-pass","name":%q}`, email, name))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("register %s = %d %s", email, resp.StatusCode, resp.Body)
	}
	var body struct {
		Token string `json:"token"`
		User  struct {
			ID string `json:"id"`
		} `json:"user"`
	}
	if err := json.Unmarshal([]byte(resp.Body), &body); err != nil {
		t.Fatal(err)
	}
	return session{token: body.Token, id: body.User.ID}
}

func countNotifications(t *testing.T, jobID string) int {
	t.Helper()
	return len(notificationMessages(t, jobID))
}

func notificationMessages(t *testing.T, jobID string) []string {
	t.Helper()
	database, err := db.NewDatabase()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	rows, err := database.GetDB().Query(`SELECT message FROM notifications WHERE job_id = $1 ORDER BY created_at, id`, jobID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var messages []string
	for rows.Next() {
		var message string
		if err := rows.Scan(&message); err != nil {
			t.Fatal(err)
		}
		messages = append(messages, message)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return messages
}

func decodeEvents(t *testing.T, body string) []models.JobEvent {
	t.Helper()
	var events []models.JobEvent
	if err := json.Unmarshal([]byte(body), &events); err != nil {
		t.Fatalf("decode events %q: %v", body, err)
	}
	return events
}

type recorded struct {
	StatusCode int
	Header     http.Header
	Body       string
}

func newBehaviorServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv, _ := newBareBehaviorServer(t)
	registered := doAs(t, srv, "", http.MethodPost, "/api/register", `{
		"email": "behavior@example.com",
		"password": "behavior-pass",
		"name": "Behavior"
	}`)
	if registered.StatusCode != http.StatusCreated {
		t.Fatalf("register behavior user: %d %s", registered.StatusCode, registered.Body)
	}
	var session struct {
		Token string `json:"token"`
		User  struct {
			ID string `json:"id"`
		} `json:"user"`
	}
	if err := json.Unmarshal([]byte(registered.Body), &session); err != nil {
		t.Fatalf("decode register: %v", err)
	}
	if session.Token == "" || session.User.ID == "" {
		t.Fatalf("register session = %+v", session)
	}
	behaviorToken = session.Token
	behaviorUserID = session.User.ID
	return srv
}

func newBareBehaviorServer(t *testing.T) (*httptest.Server, *db.Database) {
	t.Helper()
	t.Setenv("DB_NAME", "cronsentry_test")
	ensureTestDatabase(t)

	database, err := db.NewDatabase()
	if err != nil {
		t.Fatalf("connect test database: %v", err)
	}
	t.Cleanup(func() { database.Close() })
	if err := database.InitDatabase(); err != nil {
		t.Fatalf("init schema: %v", err)
	}
	if _, err := database.GetDB().Exec(`TRUNCATE TABLE users RESTART IDENTITY CASCADE`); err != nil {
		t.Fatalf("truncate users: %v", err)
	}
	if _, err := database.GetDB().Exec(`TRUNCATE TABLE stripe_events`); err != nil {
		t.Fatalf("truncate stripe events: %v", err)
	}

	srv := httptest.NewServer(NewServer(database, log.New(io.Discard, "", 0)).Router())
	t.Cleanup(srv.Close)
	return srv, database
}

func TestClosedRegistrationAllowsInvitedEmail(t *testing.T) {
	t.Setenv("DISABLE_REGISTER", "true")
	srv, database := newBareBehaviorServer(t)
	if _, err := database.CreateUser("owner@example.com", "Owner", "behavior-pass"); err != nil {
		t.Fatal(err)
	}
	owner := doAs(t, srv, "", http.MethodPost, "/api/login", `{"email":"owner@example.com","password":"behavior-pass"}`)
	if owner.StatusCode != http.StatusOK {
		t.Fatalf("login = %d %s", owner.StatusCode, owner.Body)
	}
	var session struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal([]byte(owner.Body), &session); err != nil || session.Token == "" {
		t.Fatalf("owner session = %s %v", owner.Body, err)
	}

	closed := doAs(t, srv, "", http.MethodPost, "/api/register", `{"email":"stranger@example.com","password":"behavior-pass","name":"Stranger"}`)
	if closed.StatusCode != http.StatusForbidden || strings.TrimSpace(closed.Body) != "Registration is closed" {
		t.Fatalf("stranger = %d %q", closed.StatusCode, closed.Body)
	}
	existing := doAs(t, srv, "", http.MethodPost, "/api/register", `{"email":"owner@example.com","password":"behavior-pass","name":"Owner"}`)
	if existing.StatusCode != http.StatusForbidden || strings.TrimSpace(existing.Body) != "Registration is closed" {
		t.Fatalf("existing email = %d %q", existing.StatusCode, existing.Body)
	}
	short := doAs(t, srv, "", http.MethodPost, "/api/register", `{"email":"short@example.com","password":"short","name":"Short"}`)
	if short.StatusCode != http.StatusBadRequest || strings.TrimSpace(short.Body) != "Password must be at least 8 characters" {
		t.Fatalf("short password = %d %q", short.StatusCode, short.Body)
	}

	created := doAs(t, srv, session.Token, http.MethodPost, "/api/jobs", `{"name":"Private backup","schedule":"0 0 * * *","grace_time":5}`)
	if created.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d %s", created.StatusCode, created.Body)
	}
	job := decodeJob(t, created.Body)
	var workspaces []models.Workspace
	if err := json.Unmarshal([]byte(doAs(t, srv, session.Token, http.MethodGet, "/api/workspaces", "").Body), &workspaces); err != nil || len(workspaces) != 1 {
		t.Fatalf("workspaces = %+v %v", workspaces, err)
	}
	invited := doAs(t, srv, session.Token, http.MethodPost, "/api/workspaces/"+workspaces[0].ID+"/invites", `{"email":"guest@example.com"}`)
	if invited.StatusCode != http.StatusCreated {
		t.Fatalf("invite = %d %s", invited.StatusCode, invited.Body)
	}
	guest := doAs(t, srv, "", http.MethodPost, "/api/register", `{"email":"guest@example.com","password":"behavior-pass","name":"Guest"}`)
	if guest.StatusCode != http.StatusCreated {
		t.Fatalf("invited register = %d %s", guest.StatusCode, guest.Body)
	}
	var guestSession struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal([]byte(guest.Body), &guestSession); err != nil || guestSession.Token == "" {
		t.Fatal(err)
	}
	jobs := decodeJobs(t, doAs(t, srv, guestSession.Token, http.MethodGet, "/api/jobs", "").Body)
	if len(jobs) != 1 || jobs[0].ID != job.ID {
		t.Fatalf("guest jobs = %+v", jobs)
	}
}

func ensureTestDatabase(t *testing.T) {
	t.Helper()
	host := envOr("DB_HOST", "localhost")
	port := envOr("DB_PORT", "5432")
	user := envOr("DB_USER", "postgres")
	password := envOr("DB_PASSWORD", "postgres")
	sslmode := envOr("DB_SSLMODE", "disable")
	admin, err := sql.Open("postgres", fmt.Sprintf("host=%s port=%s user=%s password=%s dbname=postgres sslmode=%s", host, port, user, password, sslmode))
	if err != nil {
		t.Fatalf("open admin db: %v", err)
	}
	defer admin.Close()
	if err := admin.Ping(); err != nil {
		t.Fatalf("postgres is required for behavior tests: %v", err)
	}
	if _, err := admin.Exec(`CREATE DATABASE cronsentry_test`); err != nil && !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("create test database: %v", err)
	}
}

func sessionCookieCleared(header http.Header) bool {
	for _, cookie := range (&http.Response{Header: header}).Cookies() {
		if cookie.Name == "opensentry_session" && cookie.MaxAge < 0 {
			return true
		}
	}
	return false
}

func do(t *testing.T, srv *httptest.Server, method, path, body string) recorded {
	t.Helper()
	return doAs(t, srv, behaviorToken, method, path, body)
}

func doAs(t *testing.T, srv *httptest.Server, token, method, path, body string) recorded {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, bytes.NewBufferString(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return recorded{StatusCode: resp.StatusCode, Header: resp.Header.Clone(), Body: string(payload)}
}

func decodeJob(t *testing.T, body string) models.Job {
	t.Helper()
	var job models.Job
	if err := json.Unmarshal([]byte(body), &job); err != nil {
		t.Fatalf("decode job %q: %v", body, err)
	}
	return job
}

func decodeJobs(t *testing.T, body string) []models.Job {
	t.Helper()
	var jobs []models.Job
	if err := json.Unmarshal([]byte(body), &jobs); err != nil {
		t.Fatalf("decode jobs %q: %v", body, err)
	}
	return jobs
}

var (
	behaviorToken  string
	behaviorUserID string
)

func envOr(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
