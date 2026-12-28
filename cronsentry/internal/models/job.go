package models

import (
	"time"
)

type JobStatus string

const (
	StatusHealthy JobStatus = "healthy"
	StatusMissing JobStatus = "missing"
	StatusPaused  JobStatus = "paused"
)

type Job struct {
	ID             string     `json:"id" db:"id"`
	Name           string     `json:"name" db:"name"`
	Description    string     `json:"description" db:"description"`
	Schedule       string     `json:"schedule" db:"schedule"`
	Timezone       string     `json:"timezone" db:"timezone"`
	GraceTime      int        `json:"grace_time" db:"grace_time"` // minutes
	LastPing       time.Time  `json:"last_ping" db:"last_ping"`
	NextExpect     time.Time  `json:"next_expect" db:"next_expect"`
	Status         JobStatus  `json:"status" db:"status"`
	UserID         string     `json:"user_id" db:"user_id"`
	WorkspaceID    string     `json:"workspace_id" db:"workspace_id"`
	PingToken      string     `json:"ping_token" db:"ping_token"`
	StartedAt      *time.Time `json:"started_at,omitempty" db:"started_at"`
	LastDurationMs *int64     `json:"last_duration_ms,omitempty" db:"last_duration_ms"`
	LastBody       string     `json:"last_body,omitempty" db:"last_body"`
	CreatedAt      time.Time  `json:"created_at" db:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at" db:"updated_at"`
}

type JobEventType string

const (
	TypePing     JobEventType = "ping"
	TypeStart    JobEventType = "start"
	TypeFail     JobEventType = "fail"
	TypeMiss     JobEventType = "miss"
	TypeRecovery JobEventType = "recovery"
)

type JobEvent struct {
	ID        string       `json:"id" db:"id"`
	JobID     string       `json:"job_id" db:"job_id"`
	Type      JobEventType `json:"type" db:"type"`
	Data      string       `json:"data" db:"data"` // additional data as JSON string
	CreatedAt time.Time    `json:"created_at" db:"created_at"`
}

type WorkspaceRole string

const (
	RoleAdmin  WorkspaceRole = "admin"
	RoleMember WorkspaceRole = "member"
)

type Workspace struct {
	ID     string        `json:"id"`
	Name   string        `json:"name"`
	Role   WorkspaceRole `json:"role"`
	Active bool          `json:"active"`
}

type WorkspaceMember struct {
	UserID string        `json:"user_id"`
	Email  string        `json:"email"`
	Name   string        `json:"name"`
	Role   WorkspaceRole `json:"role"`
}

type WorkspaceInvite struct {
	ID            string        `json:"id"`
	WorkspaceID   string        `json:"workspace_id"`
	WorkspaceName string        `json:"workspace_name"`
	Email         string        `json:"email"`
	Role          WorkspaceRole `json:"role"`
	Token         string        `json:"token"`
	CreatedAt     time.Time     `json:"created_at"`
}

type User struct {
	ID        string    `json:"id" db:"id"`
	Email     string    `json:"email" db:"email"`
	Name      string    `json:"name" db:"name"`
	Password  string    `json:"-" db:"password_hash"` // never returned in JSON
	CreatedAt time.Time `json:"created_at" db:"created_at"`
	UpdatedAt time.Time `json:"updated_at" db:"updated_at"`
}
