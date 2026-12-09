package client

import (
	"context"
	"net/http"
)

// ─── CCP Monitor (cetic-cloud-platform#2226) ────────────────────────────────

// MonitorWorkspace mirrors MonitorWorkspaceResponse. Timestamps are kept as
// the API renders them (RFC 3339); `daily_cap_reached_on` is a date.
type MonitorWorkspace struct {
	ID                   string  `json:"id"`
	Name                 string  `json:"name"`
	Description          *string `json:"description"`
	Region               string  `json:"region"`
	Status               string  `json:"status"`
	ErrorMessage         *string `json:"error_message"`
	MetricsRetentionDays int64   `json:"metrics_retention_days"`
	LogsRetentionDays    int64   `json:"logs_retention_days"`
	TracesRetentionDays  int64   `json:"traces_retention_days"`
	DailyCapCents        *int64  `json:"daily_cap_cents"`
	DailyCapAlertPct     *int64  `json:"daily_cap_alert_pct"`
	DailyCapReachedOn    *string `json:"daily_cap_reached_on"`
	DailyCapReached      bool    `json:"daily_cap_reached"`
	CreatedAt            string  `json:"created_at"`
	UpdatedAt            string  `json:"updated_at"`
}

// MonitorWorkspaceCreateRequest is the body of `POST /v1/monitor/workspaces`.
// An absent retention takes the platform default (30 days); an absent
// `daily_cap_alert_pct` takes 80.
type MonitorWorkspaceCreateRequest struct {
	Name                 string  `json:"name"`
	Region               string  `json:"region"`
	Description          *string `json:"description,omitempty"`
	MetricsRetentionDays *int64  `json:"metrics_retention_days,omitempty"`
	LogsRetentionDays    *int64  `json:"logs_retention_days,omitempty"`
	TracesRetentionDays  *int64  `json:"traces_retention_days,omitempty"`
	DailyCapCents        *int64  `json:"daily_cap_cents,omitempty"`
	DailyCapAlertPct     *int64  `json:"daily_cap_alert_pct,omitempty"`
}

// MonitorWorkspaceUpdate is the body of `PATCH /v1/monitor/workspaces/{id}`.
// A key that is absent leaves the field unchanged; a key mapped to nil sends
// an explicit JSON `null`, which clears `description` and `daily_cap_cents`.
// The API also accepts a null `daily_cap_alert_pct`, but the provider never
// sends one: the attribute defaults to 80, so removing it sends 80 again. The
// platform ignores a null retention. A map, not a
// struct: `omitempty` cannot tell "absent" from "null".
type MonitorWorkspaceUpdate map[string]any

// MonitorSource mirrors MonitorSourceResponse: a resource connected to a
// workspace (agentless collection of its platform metrics).
type MonitorSource struct {
	ID              string  `json:"id"`
	ResourceType    string  `json:"resource_type"`
	ResourceID      string  `json:"resource_id"`
	Status          string  `json:"status"`
	ErrorMessage    *string `json:"error_message"`
	ErrorCode       *string `json:"error_code"`
	LastCollectedAt *string `json:"last_collected_at"`
	CreatedAt       string  `json:"created_at"`
	Stale           bool    `json:"stale"`
	StaleReason     *string `json:"stale_reason"`
}

// MonitorSourceCandidate is one element of `GET …/sources`: a resource of the
// organisation, with `source` set when it is connected to THIS workspace.
type MonitorSourceCandidate struct {
	Type   string         `json:"type"`
	ID     string         `json:"id"`
	Name   string         `json:"name"`
	Source *MonitorSource `json:"source"`
}

// MonitorSourceRef is one resource of `POST …/sources`.
type MonitorSourceRef struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

// MonitorSourcesConnectRequest is the body of `POST …/sources` (all or nothing).
type MonitorSourcesConnectRequest struct {
	Resources []MonitorSourceRef `json:"resources"`
}

const monitorWorkspacesPath = "/v1/monitor/workspaces"

func (c *Client) CreateMonitorWorkspace(ctx context.Context, req MonitorWorkspaceCreateRequest) (*MonitorWorkspace, error) {
	var out MonitorWorkspace
	if err := c.do(ctx, http.MethodPost, monitorWorkspacesPath, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetMonitorWorkspace returns 404 for an unknown or deleted workspace.
func (c *Client) GetMonitorWorkspace(ctx context.Context, id string) (*MonitorWorkspace, error) {
	var out MonitorWorkspace
	if err := c.do(ctx, http.MethodGet, monitorWorkspacesPath+"/"+id, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) UpdateMonitorWorkspace(ctx context.Context, id string, req MonitorWorkspaceUpdate) (*MonitorWorkspace, error) {
	var out MonitorWorkspace
	if err := c.do(ctx, http.MethodPatch, monitorWorkspacesPath+"/"+id, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteMonitorWorkspace starts the deletion (202). The teardown takes hours
// server-side; a 409 means it is already in progress.
func (c *Client) DeleteMonitorWorkspace(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, monitorWorkspacesPath+"/"+id, nil, nil)
}

// ListMonitorSources returns the candidate resources of a workspace. There is
// no GET for a single source: readers look it up here by `source.id`.
func (c *Client) ListMonitorSources(ctx context.Context, workspaceID string) ([]MonitorSourceCandidate, error) {
	var out []MonitorSourceCandidate
	if err := c.do(ctx, http.MethodGet, monitorWorkspacesPath+"/"+workspaceID+"/sources", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ConnectMonitorSources connects resources to a workspace (201, all or
// nothing) and returns the created sources.
func (c *Client) ConnectMonitorSources(ctx context.Context, workspaceID string, req MonitorSourcesConnectRequest) ([]MonitorSource, error) {
	var out []MonitorSource
	if err := c.do(ctx, http.MethodPost, monitorWorkspacesPath+"/"+workspaceID+"/sources", req, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) DisconnectMonitorSource(ctx context.Context, workspaceID, sourceID string) error {
	return c.do(ctx, http.MethodDelete, monitorWorkspacesPath+"/"+workspaceID+"/sources/"+sourceID, nil, nil)
}
