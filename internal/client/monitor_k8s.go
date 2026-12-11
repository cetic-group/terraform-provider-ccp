// Client methods for the CCP Monitor collector of a managed Kubernetes
// cluster (cetic-cloud-platform#2229).
package client

import (
	"context"
	"net/http"
	"strings"
)

// MonitorK8sRemovalInProgress is the code of the 409 returned while the
// collector is still being removed from the cluster.
const MonitorK8sRemovalInProgress = "monitor_ccks_retrait_en_cours"

// MonitorK8sCollector mirrors MonitorCcksCollectorResponse.
type MonitorK8sCollector struct {
	ClusterID             string   `json:"cluster_id"`
	WorkspaceID           string   `json:"workspace_id"`
	Signals               []string `json:"signals"`
	Status                string   `json:"status"`
	ErrorCode             *string  `json:"error_code"`
	ErrorMessage          *string  `json:"error_message"`
	CreatedAt             string   `json:"created_at"`
	InClusterEndpointGRPC string   `json:"in_cluster_endpoint_grpc"`
	InClusterEndpointHTTP string   `json:"in_cluster_endpoint_http"`
}

// MonitorK8sCollectorPutRequest is the PUT body.
type MonitorK8sCollectorPutRequest struct {
	WorkspaceID string   `json:"workspace_id"`
	Signals     []string `json:"signals"`
}

func monitorK8sPath(clusterID string) string { return "/v1/monitor/ccks-clusters/" + clusterID }

// GetMonitorK8sCollector returns a 404 when the cluster is not connected.
func (c *Client) GetMonitorK8sCollector(ctx context.Context, clusterID string) (*MonitorK8sCollector, error) {
	var out MonitorK8sCollector
	if err := c.do(ctx, http.MethodGet, monitorK8sPath(clusterID), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// PutMonitorK8sCollector connects the cluster, or changes its workspace or
// signals. It silently moves a cluster connected to another workspace.
func (c *Client) PutMonitorK8sCollector(ctx context.Context, clusterID string, req MonitorK8sCollectorPutRequest) (*MonitorK8sCollector, error) {
	var out MonitorK8sCollector
	if err := c.do(ctx, http.MethodPut, monitorK8sPath(clusterID), req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteMonitorK8sCollector requests the removal, done in the background.
func (c *Client) DeleteMonitorK8sCollector(ctx context.Context, clusterID string) error {
	return c.do(ctx, http.MethodDelete, monitorK8sPath(clusterID), nil, nil)
}

// LockMonitorK8sCollector serializes the connections of a cluster within this
// process: the PUT has no precondition, so two resources naming the same
// cluster would both find it free.
func (c *Client) LockMonitorK8sCollector(ctx context.Context, clusterID string) (func(), error) {
	v, _ := c.monitorK8sLocks.LoadOrStore(strings.ToLower(clusterID), make(chan struct{}, 1))
	lock := v.(chan struct{})
	select {
	case lock <- struct{}{}:
		return func() { <-lock }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
