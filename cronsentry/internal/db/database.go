package db

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/google/uuid"
	_ "github.com/lib/pq"
	"github.com/zigamedved/OpenSentry/internal/models"
	"github.com/zigamedved/OpenSentry/internal/schedule"
)

// ErrJobNotFound is returned when a job ID does not exist.
var ErrJobNotFound = errors.New("job not found")

// requireJob maps GetJob's (nil, nil) missing-row result to ErrJobNotFound.
func requireJob(job *models.Job, err error) (*models.Job, error) {
	if err != nil {
		return nil, err
	}
	if job == nil {
		return nil, ErrJobNotFound
	}
	return job, nil
}

type Database struct {
	db *sql.DB
}

func NewDatabase() (*Database, error) {
	host := getEnv("DB_HOST", "localhost")
	port := getEnv("DB_PORT", "5432")
	user := getEnv("DB_USER", "postgres")
	password := getEnv("DB_PASSWORD", "postgres")
	dbname := getEnv("DB_NAME", "cronsentry")
	sslmode := getEnv("DB_SSLMODE", "disable")

	connStr := fmt.Sprintf("host=%s port=%s user=%s password=%s dbname=%s sslmode=%s",
		host, port, user, password, dbname, sslmode)

	db, err := sql.Open("postgres", connStr)
	if err != nil {
		return nil, fmt.Errorf("error connecting to database: %w", err)
	}

	err = db.Ping()
	if err != nil {
		return nil, fmt.Errorf("error pinging database: %w", err)
	}

	db.SetMaxOpenConns(25)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(5 * time.Minute)

	return &Database{db: db}, nil
}

func (d *Database) Close() error {
	return d.db.Close()
}

func scanJobFields(job *models.Job) []any {
	return []any{
		&job.ID, &job.Name, &job.Description, &job.Schedule, &job.Timezone,
		&job.GraceTime, &job.LastPing, &job.NextExpect,
		&job.Status, &job.UserID, &job.CreatedAt, &job.UpdatedAt, &job.PingToken,
		&job.StartedAt, &job.LastDurationMs, &job.LastBody, &job.WorkspaceID,
	}
}

func (d *Database) scanJob(row *sql.Row) (*models.Job, error) {
	var job models.Job
	err := row.Scan(scanJobFields(&job)...)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, fmt.Errorf("error querying job: %w", err)
	}
	return &job, nil
}

const jobSelect = `
	SELECT id, name, description, schedule, timezone, grace_time,
	       last_ping, next_expect, status, user_id, created_at, updated_at, ping_token,
	       started_at, last_duration_ms, last_body, workspace_id
	FROM jobs
`

func (d *Database) GetJob(id string) (*models.Job, error) {
	return d.scanJob(d.db.QueryRow(jobSelect+` WHERE id = $1`, id))
}

// GetJobForUser returns the job when userID is a member of its workspace.
// A missing row and a job in someone else's workspace both come back as (nil, nil).
func (d *Database) GetJobForUser(id, userID string) (*models.Job, error) {
	return d.scanJob(d.db.QueryRow(jobSelect+`
		WHERE id = $1 AND EXISTS (
			SELECT 1 FROM workspace_members m
			WHERE m.workspace_id = jobs.workspace_id AND m.user_id = $2
		)`, id, userID))
}

func (d *Database) GetJobByPingToken(token string) (*models.Job, error) {
	return d.scanJob(d.db.QueryRow(jobSelect+` WHERE ping_token = $1`, token))
}

func (d *Database) ListJobsByUser(userID string) ([]*models.Job, error) {
	rows, err := d.db.Query(jobSelect+`
		WHERE workspace_id = (SELECT active_workspace_id FROM users WHERE id = $1)
		ORDER BY created_at DESC`, userID)
	if err != nil {
		return nil, fmt.Errorf("error querying jobs: %w", err)
	}
	defer rows.Close()

	var jobs []*models.Job
	for rows.Next() {
		var job models.Job
		if err := rows.Scan(scanJobFields(&job)...); err != nil {
			return nil, fmt.Errorf("error scanning job row: %w", err)
		}
		jobs = append(jobs, &job)
	}

	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating job rows: %w", err)
	}

	return jobs, nil
}

func (d *Database) CreateJob(job *models.Job) error {
	if job.ID == "" {
		job.ID = uuid.New().String()
	}
	if job.PingToken == "" {
		job.PingToken = uuid.New().String()
	}
	if job.WorkspaceID == "" {
		if err := d.EnsurePersonalWorkspace(job.UserID); err != nil {
			return err
		}
		if err := d.db.QueryRow(`SELECT active_workspace_id FROM users WHERE id = $1`, job.UserID).Scan(&job.WorkspaceID); err != nil {
			return fmt.Errorf("error finding workspace: %w", err)
		}
	}

	if job.Timezone == "" {
		job.Timezone = schedule.DefaultTimezone
	}

	now := time.Now().UTC()
	job.CreatedAt = now
	job.UpdatedAt = now

	query := `
		INSERT INTO jobs (id, name, description, schedule, timezone, grace_time,
		                 last_ping, next_expect, status, user_id, created_at, updated_at, ping_token, workspace_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
	`
	_, err := d.db.Exec(query,
		job.ID, job.Name, job.Description, job.Schedule, job.Timezone,
		job.GraceTime, job.LastPing, job.NextExpect,
		job.Status, job.UserID, job.CreatedAt, job.UpdatedAt, job.PingToken, job.WorkspaceID,
	)
	if err != nil {
		return fmt.Errorf("error creating job: %w", err)
	}

	return nil
}

func (d *Database) UpdateJob(job *models.Job) error {
	job.UpdatedAt = time.Now().UTC()

	query := `
		UPDATE jobs
		SET name = $1, description = $2, schedule = $3, timezone = $4,
		grace_time = $5, last_ping = $6, next_expect = $7, 
		status = $8, updated_at = $9
		WHERE id = $10 AND user_id = $11
	`
	result, err := d.db.Exec(query,
		job.Name, job.Description, job.Schedule, job.Timezone,
		job.GraceTime, job.LastPing, job.NextExpect, job.Status,
		job.UpdatedAt, job.ID, job.UserID,
	)
	if err != nil {
		return fmt.Errorf("error updating job: %w", err)
	}

	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("error getting rows affected: %w", err)
	}

	if rows == 0 {
		return fmt.Errorf("job not found or not owned by user")
	}

	return nil
}

func (d *Database) RotatePingToken(id, userID string) (*models.Job, error) {
	token := uuid.New().String()
	now := time.Now().UTC()
	result, err := d.db.Exec(`
		UPDATE jobs
		SET ping_token = $1, updated_at = $2
		WHERE id = $3 AND EXISTS (
			SELECT 1 FROM workspace_members m
			WHERE m.workspace_id = jobs.workspace_id AND m.user_id = $4
		)
	`, token, now, id, userID)
	if err != nil {
		return nil, fmt.Errorf("error rotating ping token: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("error getting rows affected: %w", err)
	}
	if rows == 0 {
		return nil, ErrJobNotFound
	}
	return requireJob(d.GetJobForUser(id, userID))
}

func (d *Database) RecordPing(token string) error {
	return d.RecordPingSignal(token, "success", "", false)
}

func getEnv(key, defaultValue string) string {
	if value, exists := os.LookupEnv(key); exists {
		return value
	}
	return defaultValue
}

func (d *Database) GetDB() *sql.DB {
	return d.db
}

func (d *Database) ListJobEvents(jobID, userID string, limit int) ([]*models.JobEvent, error) {
	if limit < 1 {
		limit = 50
	}
	if limit > 100 {
		limit = 100
	}

	rows, err := d.db.Query(`
		SELECT e.id, e.job_id, e.type, e.data::text, e.created_at
		FROM job_events e
		JOIN jobs j ON j.id = e.job_id
		WHERE e.job_id = $1 AND EXISTS (
			SELECT 1 FROM workspace_members m
			WHERE m.workspace_id = j.workspace_id AND m.user_id = $2
		)
		ORDER BY e.created_at DESC, e.id DESC
		LIMIT $3
	`, jobID, userID, limit)
	if err != nil {
		return nil, fmt.Errorf("error querying job events: %w", err)
	}
	defer rows.Close()

	events := make([]*models.JobEvent, 0)
	for rows.Next() {
		var event models.JobEvent
		if err := rows.Scan(&event.ID, &event.JobID, &event.Type, &event.Data, &event.CreatedAt); err != nil {
			return nil, fmt.Errorf("error scanning job event: %w", err)
		}
		events = append(events, &event)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating job events: %w", err)
	}
	return events, nil
}

func (d *Database) DeleteJob(id, userID string) error {
	query := `
		DELETE FROM jobs
		WHERE id = $1 AND EXISTS (
			SELECT 1 FROM workspace_members m
			WHERE m.workspace_id = jobs.workspace_id AND m.user_id = $2
		)`
	result, err := d.db.Exec(query, id, userID)
	if err != nil {
		return fmt.Errorf("error deleting job: %w", err)
	}

	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("error getting rows affected: %w", err)
	}

	if rows == 0 {
		return fmt.Errorf("job not found")
	}

	return nil
}
