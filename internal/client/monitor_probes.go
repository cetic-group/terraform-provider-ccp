// Client methods for the watched addresses ("probes") of a CCP Monitor
// workspace (cetic-cloud-platform#2224, #2291).
package client

import (
	"context"
	"net/http"
)

// MonitorProbe mirrors MonitorProbeResponse, without the last test results.
// Scope is empty on a platform older than #2291: the address is then public.
type MonitorProbe struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Kind            string   `json:"kind"`
	Target          string   `json:"target"`
	IntervalSeconds int64    `json:"interval_seconds"`
	Enabled         bool     `json:"enabled"`
	CreatedAt       string   `json:"created_at"`
	Scope           string   `json:"scope"`
	VPCID           *string  `json:"vpc_id"`
	TesterStatus    *string  `json:"tester_status"`
	TesterIPs       []string `json:"tester_ips"`
}

// MonitorProbeCreateRequest is the POST body. Scope and VPCID are only sent
// for a private address: the body of a public one is unchanged by #2291.
type MonitorProbeCreateRequest struct {
	Name            string  `json:"name"`
	Kind            string  `json:"kind"`
	Target          string  `json:"target"`
	IntervalSeconds int64   `json:"interval_seconds"`
	Scope           *string `json:"scope,omitempty"`
	VPCID           *string `json:"vpc_id,omitempty"`
}

// MonitorProbeUpdateRequest is the PATCH body: an absent field is unchanged,
// the platform refuses an explicit null.
type MonitorProbeUpdateRequest struct {
	Name            *string `json:"name,omitempty"`
	Target          *string `json:"target,omitempty"`
	IntervalSeconds *int64  `json:"interval_seconds,omitempty"`
	Enabled         *bool   `json:"enabled,omitempty"`
}

func monitorProbesPath(workspaceID string) string {
	return monitorWorkspacesPath + "/" + workspaceID + "/probes"
}

// ListMonitorProbes returns the watched addresses of a workspace. There is no
// GET for a single one.
func (c *Client) ListMonitorProbes(ctx context.Context, workspaceID string) ([]MonitorProbe, error) {
	var out []MonitorProbe
	if err := c.do(ctx, http.MethodGet, monitorProbesPath(workspaceID), nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) CreateMonitorProbe(ctx context.Context, workspaceID string, req MonitorProbeCreateRequest) (*MonitorProbe, error) {
	var out MonitorProbe
	if err := c.do(ctx, http.MethodPost, monitorProbesPath(workspaceID), req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) UpdateMonitorProbe(ctx context.Context, workspaceID, id string, req MonitorProbeUpdateRequest) (*MonitorProbe, error) {
	var out MonitorProbe
	if err := c.do(ctx, http.MethodPatch, monitorProbesPath(workspaceID)+"/"+id, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteMonitorProbe(ctx context.Context, workspaceID, id string) error {
	return c.do(ctx, http.MethodDelete, monitorProbesPath(workspaceID)+"/"+id, nil, nil)
}
