// Client methods for the CCP Monitor alerting surface
// (cetic-cloud-platform#2227): alert rules, action groups and the static
// alert template catalog, all scoped to a monitoring workspace under
// /v1/monitor/workspaces/{ws_id}.
//
// Action group receiver URLs (webhook, Slack, Teams) are write-only: the API
// stores them encrypted and only ever returns a `url_hint`
// (`https://hooks.example.com/…`). The HMAC `signing_secret` of the group is
// returned once, by the create (and rotate-secret) call.
package client

import (
	"context"
	"net/http"
	"net/url"
)

// ─── Action groups ───────────────────────────────────────────────────────────

// MonitorReceiver is one notification target of an action group, as sent.
// Email receivers carry Address, the others URL.
type MonitorReceiver struct {
	Type    string  `json:"type"`
	Address *string `json:"address,omitempty"`
	URL     *string `json:"url,omitempty"`
}

// MonitorReceiverResponse is one receiver as returned: the URL is never
// rendered, only its hint.
type MonitorReceiverResponse struct {
	Type    string  `json:"type"`
	Address *string `json:"address"`
	URLHint *string `json:"url_hint"`
}

// MonitorActionGroup is the response shape of /action-groups{,/<id>}.
// SigningSecret is only present on create and rotate-secret.
type MonitorActionGroup struct {
	ID            string                    `json:"id"`
	WorkspaceID   string                    `json:"workspace_id"`
	Name          string                    `json:"name"`
	Description   *string                   `json:"description"`
	Receivers     []MonitorReceiverResponse `json:"receivers"`
	RuleCount     int64                     `json:"rule_count"`
	SigningSecret *string                   `json:"signing_secret,omitempty"`
	CreatedAt     string                    `json:"created_at"`
	UpdatedAt     string                    `json:"updated_at"`
}

// MonitorActionGroupCreateRequest is the POST body.
type MonitorActionGroupCreateRequest struct {
	Name        string            `json:"name"`
	Description *string           `json:"description,omitempty"`
	Receivers   []MonitorReceiver `json:"receivers"`
}

// MonitorActionGroupUpdateRequest is the PATCH body. Receivers replaces the
// whole list and must carry the URLs again.
type MonitorActionGroupUpdateRequest struct {
	Name        *string           `json:"name,omitempty"`
	Description *string           `json:"description,omitempty"`
	Receivers   []MonitorReceiver `json:"receivers,omitempty"`
}

func monitorWSPath(wsID string) string {
	return "/v1/monitor/workspaces/" + url.PathEscape(wsID)
}

func (c *Client) CreateMonitorActionGroup(ctx context.Context, wsID string, req MonitorActionGroupCreateRequest) (*MonitorActionGroup, error) {
	var out MonitorActionGroup
	if err := c.do(ctx, http.MethodPost, monitorWSPath(wsID)+"/action-groups", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) GetMonitorActionGroup(ctx context.Context, wsID, id string) (*MonitorActionGroup, error) {
	var out MonitorActionGroup
	if err := c.do(ctx, http.MethodGet, monitorWSPath(wsID)+"/action-groups/"+url.PathEscape(id), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) UpdateMonitorActionGroup(ctx context.Context, wsID, id string, req MonitorActionGroupUpdateRequest) (*MonitorActionGroup, error) {
	var out MonitorActionGroup
	if err := c.do(ctx, http.MethodPatch, monitorWSPath(wsID)+"/action-groups/"+url.PathEscape(id), req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteMonitorActionGroup(ctx context.Context, wsID, id string) error {
	return c.do(ctx, http.MethodDelete, monitorWSPath(wsID)+"/action-groups/"+url.PathEscape(id), nil, nil)
}

// ─── Alert rules ─────────────────────────────────────────────────────────────

// MonitorAlertRule is the response shape of /alert-rules{,/<id>}.
type MonitorAlertRule struct {
	ID                        string            `json:"id"`
	WorkspaceID               string            `json:"workspace_id"`
	Name                      string            `json:"name"`
	Description               *string           `json:"description"`
	Signal                    string            `json:"signal"`
	Query                     string            `json:"query"`
	Operator                  string            `json:"operator"`
	Threshold                 float64           `json:"threshold"`
	ForSeconds                int64             `json:"for_seconds"`
	EvaluationIntervalSeconds int64             `json:"evaluation_interval_seconds"`
	Severity                  string            `json:"severity"`
	Labels                    map[string]string `json:"labels"`
	Enabled                   bool              `json:"enabled"`
	ActionGroupIDs            []string          `json:"action_group_ids"`
	Template                  *string           `json:"template"`
	Expression                string            `json:"expression"`
	SyncStatus                string            `json:"sync_status"`
	SyncError                 *string           `json:"sync_error"`
	SyncedAt                  *string           `json:"synced_at"`
	CreatedAt                 string            `json:"created_at"`
	UpdatedAt                 string            `json:"updated_at"`
}

// MonitorAlertRuleRequest is the POST body, and the PATCH body (the provider
// always sends every field it manages, `signal` excepted on PATCH).
// ActionGroupIDs and Labels are never omitted: an empty value clears them.
type MonitorAlertRuleRequest struct {
	Name                      string            `json:"name"`
	Description               *string           `json:"description,omitempty"`
	Signal                    string            `json:"signal,omitempty"`
	Query                     string            `json:"query"`
	Operator                  string            `json:"operator"`
	Threshold                 float64           `json:"threshold"`
	ForSeconds                int64             `json:"for_seconds"`
	EvaluationIntervalSeconds int64             `json:"evaluation_interval_seconds"`
	Severity                  string            `json:"severity"`
	Labels                    map[string]string `json:"labels"`
	Enabled                   bool              `json:"enabled"`
	ActionGroupIDs            []string          `json:"action_group_ids"`
	Template                  *string           `json:"template,omitempty"`
}

func (c *Client) CreateMonitorAlertRule(ctx context.Context, wsID string, req MonitorAlertRuleRequest) (*MonitorAlertRule, error) {
	var out MonitorAlertRule
	if err := c.do(ctx, http.MethodPost, monitorWSPath(wsID)+"/alert-rules", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) GetMonitorAlertRule(ctx context.Context, wsID, id string) (*MonitorAlertRule, error) {
	var out MonitorAlertRule
	if err := c.do(ctx, http.MethodGet, monitorWSPath(wsID)+"/alert-rules/"+url.PathEscape(id), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) UpdateMonitorAlertRule(ctx context.Context, wsID, id string, req MonitorAlertRuleRequest) (*MonitorAlertRule, error) {
	req.Signal = "" // immutable: never sent on PATCH
	var out MonitorAlertRule
	if err := c.do(ctx, http.MethodPatch, monitorWSPath(wsID)+"/alert-rules/"+url.PathEscape(id), req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteMonitorAlertRule(ctx context.Context, wsID, id string) error {
	return c.do(ctx, http.MethodDelete, monitorWSPath(wsID)+"/alert-rules/"+url.PathEscape(id), nil, nil)
}

// ─── Alert templates ─────────────────────────────────────────────────────────

// MonitorAlertTemplate is one entry of the static template catalog.
type MonitorAlertTemplate struct {
	ID           string  `json:"id"`
	ResourceType string  `json:"resource_type"`
	Signal       string  `json:"signal"`
	Query        string  `json:"query"`
	Operator     string  `json:"operator"`
	Threshold    float64 `json:"threshold"`
	ForSeconds   int64   `json:"for_seconds"`
	Severity     string  `json:"severity"`
}

func (c *Client) ListMonitorAlertTemplates(ctx context.Context, wsID string) ([]MonitorAlertTemplate, error) {
	var out []MonitorAlertTemplate
	if err := c.do(ctx, http.MethodGet, monitorWSPath(wsID)+"/alert-templates", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}
