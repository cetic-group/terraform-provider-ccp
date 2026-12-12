// Client methods for the keys of a CCP Monitor workspace
// (cetic-cloud-platform#2223).
package client

import (
	"context"
	"net/http"
)

// MonitorKey mirrors MonitorIngestionKeyResponse. Token is only set by the
// creation and the rotation. LastUsedAt is deliberately left out: it changes
// on its own.
type MonitorKey struct {
	ID           string   `json:"id"`
	WorkspaceID  string   `json:"workspace_id"`
	Name         string   `json:"name"`
	Prefix       string   `json:"prefix"`
	Signals      []string `json:"signals"`
	Kind         string   `json:"kind"`
	CreatedAt    string   `json:"created_at"`
	RotatedAt    *string  `json:"rotated_at"`
	RevokedAt    *string  `json:"revoked_at"`
	ManagedByCCP bool     `json:"managed_by_ccp"`
	Token        string   `json:"token"`
}

// MonitorKeyCreateRequest is the POST body.
type MonitorKeyCreateRequest struct {
	Name    string   `json:"name"`
	Signals []string `json:"signals"`
	Kind    string   `json:"kind"`
}

func monitorKeysPath(workspaceID string) string {
	return monitorWorkspacesPath + "/" + workspaceID + "/keys"
}

// ListMonitorKeys returns the keys of a workspace, revoked ones included.
// There is no GET for a single one.
func (c *Client) ListMonitorKeys(ctx context.Context, workspaceID string) ([]MonitorKey, error) {
	var out []MonitorKey
	if err := c.do(ctx, http.MethodGet, monitorKeysPath(workspaceID), nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) CreateMonitorKey(ctx context.Context, workspaceID string, req MonitorKeyCreateRequest) (*MonitorKey, error) {
	var out MonitorKey
	if err := c.do(ctx, http.MethodPost, monitorKeysPath(workspaceID), req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// RotateMonitorKey issues a new token; the former one stops working.
func (c *Client) RotateMonitorKey(ctx context.Context, workspaceID, id string) (*MonitorKey, error) {
	var out MonitorKey
	if err := c.do(ctx, http.MethodPost, monitorKeysPath(workspaceID)+"/"+id+"/rotate", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// RevokeMonitorKey revokes a key. Idempotent.
func (c *Client) RevokeMonitorKey(ctx context.Context, workspaceID, id string) error {
	return c.do(ctx, http.MethodDelete, monitorKeysPath(workspaceID)+"/"+id, nil, nil)
}
