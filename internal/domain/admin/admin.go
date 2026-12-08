package admin

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

type Role string

const (
	RoleOwner  Role = "owner"
	RoleAdmin  Role = "admin"
	RoleEditor Role = "editor"
	RoleViewer Role = "viewer"
)

type PermissionLevel string

const (
	PermissionFull   PermissionLevel = "full"
	PermissionEdit   PermissionLevel = "edit"
	PermissionView   PermissionLevel = "view"
)

type Admin struct {
	ID             uuid.UUID
	TelegramUserID int64
	Username       string
	Role           Role
	IsActive       bool
	CreatedAt      time.Time
}

type ChannelAccess struct {
	AdminID         uuid.UUID
	ChannelID       uuid.UUID
	PermissionLevel PermissionLevel
}

type AuditLog struct {
	ID           uuid.UUID
	AdminID      *uuid.UUID
	Action       string
	ResourceType string
	ResourceID   uuid.UUID
	Details      json.RawMessage
	CreatedAt    time.Time
}

func NewAuditLog(action, resourceType string, resourceID uuid.UUID, adminID *uuid.UUID, details json.RawMessage) AuditLog {
	return AuditLog{
		ID:           uuid.New(),
		AdminID:      adminID,
		Action:       action,
		ResourceType: resourceType,
		ResourceID:   resourceID,
		Details:      details,
		CreatedAt:    time.Now().UTC(),
	}
}
