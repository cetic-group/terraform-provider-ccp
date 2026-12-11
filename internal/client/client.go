// Package client wraps the CETIC Cloud REST API.
//
// All endpoints accept a Bearer API key (ccp_live_*) or JWT. Resources are
// scoped server-side via the auth context (org_id) — there is no tenant_id
// in request bodies.
//
// Errors from the API follow FastAPI convention: `{"detail": "message"}`.
// We unwrap that into a typed APIError so callers can switch on status code.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	defaultEndpoint = "https://api.cloud.cetic-group.com"
	defaultTimeout  = 30 * time.Second
	userAgent       = "terraform-provider-ccp"
)

// Client is the typed CETIC Cloud REST client.
type Client struct {
	appgwPolicyLocks sync.Map
	monitorK8sLocks  sync.Map
	endpoint         string
	apiKey           string
	httpClient       *http.Client
	userAgent        string
}

// New builds a Client. Endpoint should be the base URL without /v1 suffix
// (e.g. "https://api.cloud.cetic-group.com"). The client will append /v1 itself.
//
// apiKey must be a `ccp_live_...` API key. JWTs are also accepted but the
// provider only documents API keys.
func New(endpoint, apiKey, version string) *Client {
	if endpoint == "" {
		endpoint = defaultEndpoint
	}
	endpoint = strings.TrimRight(endpoint, "/")
	ua := userAgent
	if version != "" {
		ua = fmt.Sprintf("%s/%s", userAgent, version)
	}
	return &Client{
		endpoint:   endpoint,
		apiKey:     apiKey,
		httpClient: &http.Client{Timeout: defaultTimeout},
		userAgent:  ua,
	}
}

// APIError is returned for non-2xx responses with the parsed FastAPI detail.
type APIError struct {
	StatusCode int
	Detail     string
	// Code is the machine code of a structured error (`detail.code`), or "".
	Code   string
	Method string
	Path   string
}

func (e *APIError) Error() string {
	if e.Detail == "" {
		return fmt.Sprintf("%s %s: HTTP %d", e.Method, e.Path, e.StatusCode)
	}
	return fmt.Sprintf("%s %s: HTTP %d — %s", e.Method, e.Path, e.StatusCode, e.Detail)
}

// IsNotFound reports whether err is an APIError with status 404.
func IsNotFound(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound
}

// HasCode reports whether err is an APIError carrying this machine code.
func HasCode(err error, code string) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Code == code
}

// IsForbidden reports whether err is an *APIError with HTTP 403.
//
// A 403 from CCP is an IAM decision, never a transient condition: an explicit
// Deny always beats an Allow, so retrying or attaching another role changes
// nothing. Callers must therefore treat it differently from 404/409, which do
// clear up once provisioning settles (#72).
func IsForbidden(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusForbidden
}

// IsConflict reports whether err is an APIError with status 409.
func IsConflict(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusConflict
}

// IsUnprocessable reports whether err is an APIError with status 422.
func IsUnprocessable(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusUnprocessableEntity
}

// PollUntilDeleted blocks until `get` returns a NotFound error (resource is
// really gone server-side) or the timeout expires. Call it at the end of a
// resource Delete for any resource whose backend teardown is asynchronous
// (the API accepts the DELETE then tears down in the background, keeping the
// row in a `deleting` state for a while). Without this wait, a Terraform
// replace (destroy-then-create with the same name) re-enters Create while the
// old resource still exists → the backend POST returns 409 "already exists".
// Polling until 404 guarantees the name is free before Create runs.
func PollUntilDeleted(ctx context.Context, timeout time.Duration, get func(context.Context) error) error {
	deadline := time.Now().Add(timeout)
	for {
		err := get(ctx)
		if err != nil {
			if IsNotFound(err) {
				return nil
			}
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("deletion polling timeout after %s (resource still present server-side)", timeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Second):
		}
	}
}

// do issues a request and decodes the JSON response into out. If out is nil,
// the body is discarded. Non-2xx returns *APIError.
func (c *Client) do(ctx context.Context, method, path string, body any, out any, responseHeaders ...*http.Header) error {
	var bodyReader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("marshal body: %w", err)
		}
		bodyReader = bytes.NewReader(raw)
	}

	url := c.endpoint + path
	req, err := http.NewRequestWithContext(ctx, method, url, bodyReader)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}

	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("X-CCP-Client", "terraform")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	for _, headers := range responseHeaders {
		if headers != nil {
			*headers = resp.Header.Clone()
		}
	}

	if resp.StatusCode >= 400 {
		return parseAPIError(resp, method, path)
	}

	// 204 No Content — nothing to decode
	if resp.StatusCode == http.StatusNoContent || out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}

	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}

func parseAPIError(resp *http.Response, method, path string) error {
	body, _ := io.ReadAll(resp.Body)
	apiErr := &APIError{
		StatusCode: resp.StatusCode,
		Method:     method,
		Path:       path,
	}
	// FastAPI: {"detail": "..."} — but detail can also be a structured error
	// object {"code","message","action_url"} (unified error contract, backend
	// #618) or a list of validation errors.
	var parsed struct {
		Detail any `json:"detail"`
	}
	if err := json.Unmarshal(body, &parsed); err == nil && parsed.Detail != nil {
		switch d := parsed.Detail.(type) {
		case string:
			apiErr.Detail = d
		case map[string]any:
			apiErr.Code, _ = d["code"].(string)
			// Structured error object — surface the human-readable message,
			// falling back to code then the raw JSON. Without this a 4xx/5xx
			// carrying a dict detail would render as raw JSON to the operator.
			if msg, ok := d["message"].(string); ok && msg != "" {
				apiErr.Detail = msg
			} else if code, ok := d["code"].(string); ok && code != "" {
				apiErr.Detail = code
			} else if raw, e := json.Marshal(d); e == nil {
				apiErr.Detail = string(raw)
			}
		default:
			// Validation error array — re-encode for visibility
			if raw, e := json.Marshal(d); e == nil {
				apiErr.Detail = string(raw)
			}
		}
	} else if len(body) > 0 {
		apiErr.Detail = strings.TrimSpace(string(body))
	}
	return apiErr
}

// ─── SSH Keys ────────────────────────────────────────────────────────────────

func (c *Client) ListSSHKeys(ctx context.Context) ([]SSHKey, error) {
	var keys []SSHKey
	if err := c.do(ctx, http.MethodGet, "/v1/ssh-keys", nil, &keys); err != nil {
		return nil, err
	}
	return keys, nil
}

func (c *Client) CreateSSHKey(ctx context.Context, req SSHKeyCreateRequest) (*SSHKey, error) {
	var out SSHKey
	if err := c.do(ctx, http.MethodPost, "/v1/ssh-keys", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteSSHKey(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/ssh-keys/"+id, nil, nil)
}

// GetSSHKey fetches a single SSH key by ID. The API has no GET single endpoint
// so we list-and-filter. Returns *APIError(404) if not found.
func (c *Client) GetSSHKey(ctx context.Context, id string) (*SSHKey, error) {
	keys, err := c.ListSSHKeys(ctx)
	if err != nil {
		return nil, err
	}
	for i := range keys {
		if keys[i].ID == id {
			return &keys[i], nil
		}
	}
	return nil, &APIError{StatusCode: http.StatusNotFound, Method: http.MethodGet, Path: "/v1/ssh-keys/" + id, Detail: "ssh key not found"}
}

// ─── Bastions (secure SSH access) ────────────────────────────────────────────

func (c *Client) CreateBastion(ctx context.Context, req BastionCreateRequest) (*Bastion, error) {
	var out Bastion
	if err := c.do(ctx, http.MethodPost, "/v1/bastions", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) GetBastion(ctx context.Context, id string) (*Bastion, error) {
	var out Bastion
	if err := c.do(ctx, http.MethodGet, "/v1/bastions/"+id, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteBastion(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/bastions/"+id, nil, nil)
}

// ─── VPN gateways (WireGuard) ────────────────────────────────────────────────

func (c *Client) CreateVPNGateway(ctx context.Context, req VPNGatewayCreateRequest) (*VPNGateway, error) {
	var out VPNGateway
	if err := c.do(ctx, http.MethodPost, "/v1/vpn/gateways", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) GetVPNGateway(ctx context.Context, id string) (*VPNGateway, error) {
	var out VPNGateway
	if err := c.do(ctx, http.MethodGet, "/v1/vpn/gateways/"+id, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteVPNGateway(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/vpn/gateways/"+id, nil, nil)
}

// ─── VPN peers ───────────────────────────────────────────────────────────────

// CreateVPNPeer registers a peer on the given gateway. The returned VPNPeer
// carries `config` (and, in Model B, an embedded private key) — this is the
// only call that returns it, so the caller must persist it in state.
func (c *Client) CreateVPNPeer(ctx context.Context, gatewayID string, req VPNPeerCreateRequest) (*VPNPeer, error) {
	var out VPNPeer
	if err := c.do(ctx, http.MethodPost, "/v1/vpn/gateways/"+gatewayID+"/peers", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListVPNPeers returns all peers of a gateway. The API exposes no single-peer
// GET, so Read uses this list and filters by id client-side (provider
// pitfall #6).
func (c *Client) ListVPNPeers(ctx context.Context, gatewayID string) ([]VPNPeer, error) {
	var out []VPNPeer
	if err := c.do(ctx, http.MethodGet, "/v1/vpn/gateways/"+gatewayID+"/peers", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetVPNPeer fetches a single peer by listing the gateway's peers and matching
// on id. Returns a synthetic 404 APIError when absent so callers can reuse the
// IsNotFound drift-handling path.
func (c *Client) GetVPNPeer(ctx context.Context, gatewayID, id string) (*VPNPeer, error) {
	peers, err := c.ListVPNPeers(ctx, gatewayID)
	if err != nil {
		return nil, err
	}
	for i := range peers {
		if peers[i].ID == id {
			return &peers[i], nil
		}
	}
	return nil, &APIError{
		StatusCode: http.StatusNotFound,
		Method:     http.MethodGet,
		Path:       "/v1/vpn/gateways/" + gatewayID + "/peers/" + id,
		Detail:     "vpn peer not found",
	}
}

func (c *Client) DeleteVPNPeer(ctx context.Context, gatewayID, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/vpn/gateways/"+gatewayID+"/peers/"+id, nil, nil)
}

// ─── VPN policy (per-gateway access policy, singleton) ───────────────────────

// GetVPNPolicy fetches the access policy of a gateway. A gateway with no policy
// configured returns an empty policy (`{"groups":{}, "rules":[]}`). A 404 here
// means the gateway itself is gone.
func (c *Client) GetVPNPolicy(ctx context.Context, gatewayID string) (*VPNPolicy, error) {
	var out VPNPolicy
	if err := c.do(ctx, http.MethodGet, "/v1/vpn/gateways/"+gatewayID+"/policy", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// PutVPNPolicy replaces the gateway's access policy with the supplied body and
// returns the stored policy. Requires ADMIN role on the API token. PUTing an
// empty policy clears it (gateway reverts to default full access).
func (c *Client) PutVPNPolicy(ctx context.Context, gatewayID string, policy VPNPolicy) (*VPNPolicy, error) {
	var out VPNPolicy
	if err := c.do(ctx, http.MethodPut, "/v1/vpn/gateways/"+gatewayID+"/policy", policy, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ─── VPCs ────────────────────────────────────────────────────────────────────

func (c *Client) ListVPCs(ctx context.Context) ([]VPC, error) {
	var vpcs []VPC
	if err := c.do(ctx, http.MethodGet, "/v1/vpcs", nil, &vpcs); err != nil {
		return nil, err
	}
	return vpcs, nil
}

func (c *Client) GetVPC(ctx context.Context, id string) (*VPC, error) {
	var out VPC
	if err := c.do(ctx, http.MethodGet, "/v1/vpcs/"+id, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) CreateVPC(ctx context.Context, req VPCCreateRequest) (*VPC, error) {
	var out VPC
	if err := c.do(ctx, http.MethodPost, "/v1/vpcs", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdateVPC changes a VPC in place (PATCH /v1/vpcs/{id}). Only the non-nil
// fields of req are sent.
func (c *Client) UpdateVPC(ctx context.Context, id string, req VPCUpdateRequest) (*VPC, error) {
	var out VPC
	if err := c.do(ctx, http.MethodPatch, "/v1/vpcs/"+id, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteVPC(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/vpcs/"+id, nil, nil)
}

// ─── VNets ───────────────────────────────────────────────────────────────────

func (c *Client) ListVNets(ctx context.Context, vpcID string) ([]VNet, error) {
	var vnets []VNet
	if err := c.do(ctx, http.MethodGet, "/v1/vpcs/"+vpcID+"/vnets", nil, &vnets); err != nil {
		return nil, err
	}
	return vnets, nil
}

// GetVNet fetches a single VNet via list-and-filter (no GET single endpoint).
func (c *Client) GetVNet(ctx context.Context, vpcID, vnetID string) (*VNet, error) {
	vnets, err := c.ListVNets(ctx, vpcID)
	if err != nil {
		return nil, err
	}
	for i := range vnets {
		if vnets[i].ID == vnetID {
			return &vnets[i], nil
		}
	}
	return nil, &APIError{StatusCode: http.StatusNotFound, Method: http.MethodGet, Path: fmt.Sprintf("/v1/vpcs/%s/vnets/%s", vpcID, vnetID), Detail: "vnet not found"}
}

// FindVNetByID looks up a VNet by its UUID alone (without requiring the
// parent vpc_id). Scans all VPCs of the authenticated tenant. Used at
// plan-time by compute resources whose schema only exposes `vnet_id`, to
// validate constraints like `snat=true` against the target VNet before
// apply. Slow path (O(num_vpcs) API calls) — acceptable for plan-time.
func (c *Client) FindVNetByID(ctx context.Context, vnetID string) (*VNet, error) {
	if vnetID == "" {
		return nil, &APIError{StatusCode: http.StatusBadRequest, Detail: "empty vnetID"}
	}
	vpcs, err := c.ListVPCs(ctx)
	if err != nil {
		return nil, err
	}
	for _, vpc := range vpcs {
		vnets, err := c.ListVNets(ctx, vpc.ID)
		if err != nil {
			continue
		}
		for i := range vnets {
			if vnets[i].ID == vnetID {
				return &vnets[i], nil
			}
		}
	}
	return nil, &APIError{StatusCode: http.StatusNotFound, Method: http.MethodGet, Path: "/v1/vnets/" + vnetID, Detail: "vnet not found in any vpc"}
}

func (c *Client) CreateVNet(ctx context.Context, vpcID string, req VNetCreateRequest) (*VNet, error) {
	var out VNet
	if err := c.do(ctx, http.MethodPost, "/v1/vpcs/"+vpcID+"/vnets", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) UpdateVNet(ctx context.Context, vpcID, vnetID string, req VNetUpdateRequest) (*VNet, error) {
	var out VNet
	if err := c.do(ctx, http.MethodPatch, "/v1/vpcs/"+vpcID+"/vnets/"+vnetID, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteVNet(ctx context.Context, vpcID, vnetID string) error {
	return c.do(ctx, http.MethodDelete, "/v1/vpcs/"+vpcID+"/vnets/"+vnetID, nil, nil)
}

// SetVNetIsolation toggles VNet isolation via the dedicated firewall endpoint.
// The base PATCH /vnets endpoint does not accept `isolated`.
func (c *Client) SetVNetIsolation(ctx context.Context, vnetID string, isolated bool) error {
	body := map[string]bool{"isolated": isolated}
	return c.do(ctx, http.MethodPut, "/v1/vnets/"+vnetID+"/firewall/isolation", body, nil)
}

// DoRaw exposes the internal HTTP helper for callers that need to hit an
// endpoint not yet wrapped by a typed method (e.g. dynamic datasources).
// Prefer typed wrappers when available.
func (c *Client) DoRaw(ctx context.Context, method, path string, body any, out any) error {
	return c.do(ctx, method, path, body, out)
}

// ─── Regions ─────────────────────────────────────────────────────────────────

func (c *Client) ListRegions(ctx context.Context) ([]Region, error) {
	var regions []Region
	if err := c.do(ctx, http.MethodGet, "/v1/regions", nil, &regions); err != nil {
		return nil, err
	}
	return regions, nil
}

// ─── Containers ──────────────────────────────────────────────────────────────

func (c *Client) ListContainers(ctx context.Context, region string) ([]Container, error) {
	path := "/v1/containers"
	if region != "" {
		path += "?region=" + region
	}
	var out []Container
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) GetContainer(ctx context.Context, id string) (*Container, error) {
	var out Container
	if err := c.do(ctx, http.MethodGet, "/v1/containers/"+id, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) CreateContainer(ctx context.Context, req ContainerCreateRequest) (*Container, error) {
	var out Container
	if err := c.do(ctx, http.MethodPost, "/v1/containers", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteContainer(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/containers/"+id, nil, nil)
}

// ContainerAction posts a state transition: start | stop | restart.
func (c *Client) ContainerAction(ctx context.Context, id, action string) error {
	return c.do(ctx, http.MethodPost, "/v1/containers/"+id+"/actions",
		ContainerActionRequest{Action: action}, nil)
}

// ResizeContainerDisk grows the container's root disk. Grow-only — the API
// rejects a diskGB smaller than the current size (#577).
func (c *Client) ResizeContainerDisk(ctx context.Context, id string, diskGB int) (*Container, error) {
	var out Container
	if err := c.do(ctx, http.MethodPost, "/v1/containers/"+id+"/resize-disk",
		ContainerResizeDiskRequest{DiskGB: diskGB}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ─── Block Volumes ───────────────────────────────────────────────────────────

func (c *Client) ListBlockVolumes(ctx context.Context, region string) ([]BlockVolume, error) {
	path := "/v1/volumes"
	if region != "" {
		path += "?region=" + region
	}
	var out []BlockVolume
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) GetBlockVolume(ctx context.Context, id string) (*BlockVolume, error) {
	var out BlockVolume
	if err := c.do(ctx, http.MethodGet, "/v1/volumes/"+id, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) CreateBlockVolume(ctx context.Context, req BlockVolumeCreateRequest) (*BlockVolume, error) {
	var out BlockVolume
	if err := c.do(ctx, http.MethodPost, "/v1/volumes", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteBlockVolume(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/volumes/"+id, nil, nil)
}

func (c *Client) AttachBlockVolume(ctx context.Context, id string, req BlockVolumeAttachRequest) (*BlockVolume, error) {
	var out BlockVolume
	if err := c.do(ctx, http.MethodPost, "/v1/volumes/"+id+"/attach", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DetachBlockVolume(ctx context.Context, id string) (*BlockVolume, error) {
	var out BlockVolume
	if err := c.do(ctx, http.MethodPost, "/v1/volumes/"+id+"/detach", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) ResizeBlockVolume(ctx context.Context, id string, sizeGB int) (*BlockVolume, error) {
	var out BlockVolume
	if err := c.do(ctx, http.MethodPost, "/v1/volumes/"+id+"/resize",
		BlockVolumeResizeRequest{SizeGB: sizeGB}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ─── Public IPs ──────────────────────────────────────────────────────────────

func (c *Client) ListPublicIPs(ctx context.Context) ([]PublicIP, error) {
	var out []PublicIP
	if err := c.do(ctx, http.MethodGet, "/v1/public-ips", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetPublicIP — list+filter (no GET single endpoint).
func (c *Client) GetPublicIP(ctx context.Context, id string) (*PublicIP, error) {
	ips, err := c.ListPublicIPs(ctx)
	if err != nil {
		return nil, err
	}
	for i := range ips {
		if ips[i].ID == id {
			return &ips[i], nil
		}
	}
	return nil, &APIError{StatusCode: http.StatusNotFound, Method: http.MethodGet, Path: "/v1/public-ips/" + id, Detail: "public ip not found"}
}

// PlatformKnowsPublicIPTypes dit si l'API connaît les types d'IP publique
// (cetic-cloud-platform#1612). Une API plus ancienne ignore le champ `type` à
// l'allocation et servirait une IP d'un autre type sans erreur : ses pools ne
// portent pas la clé `type`. Une région sans pool ne permet pas de trancher —
// l'allocation échouera de toute façon.
func (c *Client) PlatformKnowsPublicIPTypes(ctx context.Context, region string) (bool, error) {
	var pools []map[string]any
	if err := c.do(ctx, http.MethodGet, "/v1/public-ips/pools?region="+url.QueryEscape(region), nil, &pools); err != nil {
		return false, err
	}
	if len(pools) == 0 {
		return true, nil
	}
	for _, p := range pools {
		if _, ok := p["type"]; ok {
			return true, nil
		}
	}
	return false, nil
}

func (c *Client) AllocatePublicIP(ctx context.Context, req PublicIPAllocateRequest) (*PublicIP, error) {
	var out PublicIP
	if err := c.do(ctx, http.MethodPost, "/v1/public-ips", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdatePublicIP patches the client-facing annotations (label + description)
// of an allocated public IP. Both fields are sent explicitly — a nil pointer
// clears the corresponding annotation server-side.
func (c *Client) UpdatePublicIP(ctx context.Context, id string, req PublicIPUpdateRequest) (*PublicIP, error) {
	var out PublicIP
	if err := c.do(ctx, http.MethodPatch, "/v1/public-ips/"+id, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) ReleasePublicIP(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/public-ips/"+id, nil, nil)
}

func (c *Client) AttachPublicIP(ctx context.Context, id string, req PublicIPAttachRequest) (*PublicIP, error) {
	var out PublicIP
	if err := c.do(ctx, http.MethodPost, "/v1/public-ips/"+id+"/attach", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DetachPublicIP(ctx context.Context, id string) (*PublicIP, error) {
	var out PublicIP
	if err := c.do(ctx, http.MethodPost, "/v1/public-ips/"+id+"/detach", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// FindPublicIPByResource returns the public IP currently attached to the
// given (resource_type, resource_id) pair, or nil if no IP is attached.
// `resource_type` is one of `container`, `vm_instance`, or `load_balancer`
// (matching the typed back-references on the `PublicIP` struct). Used by
// resource Read paths to refresh the `public_ip_id` attribute even though
// `GET /v1/<resource>/<id>` doesn't echo the UUID directly.
func (c *Client) FindPublicIPByResource(ctx context.Context, resourceType, resourceID string) (*PublicIP, error) {
	ips, err := c.ListPublicIPs(ctx)
	if err != nil {
		return nil, err
	}
	for i := range ips {
		var ref *string
		switch resourceType {
		case "container":
			ref = ips[i].ContainerID
		case "vm_instance":
			ref = ips[i].VMInstanceID
		case "load_balancer":
			ref = ips[i].LoadBalancerID
		default:
			continue
		}
		if ref != nil && *ref == resourceID {
			return &ips[i], nil
		}
	}
	return nil, nil
}

// ─── Object Buckets ──────────────────────────────────────────────────────────

func (c *Client) ListObjectBuckets(ctx context.Context, region string) ([]ObjectBucket, error) {
	path := "/v1/buckets"
	if region != "" {
		path += "?region=" + region
	}
	var out []ObjectBucket
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) GetObjectBucket(ctx context.Context, id string) (*ObjectBucket, error) {
	var out ObjectBucket
	if err := c.do(ctx, http.MethodGet, "/v1/buckets/"+id, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) CreateObjectBucket(ctx context.Context, req ObjectBucketCreateRequest) (*ObjectBucket, error) {
	var out ObjectBucket
	if err := c.do(ctx, http.MethodPost, "/v1/buckets", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) UpdateObjectBucket(ctx context.Context, id string, req ObjectBucketUpdateRequest) (*ObjectBucket, error) {
	var out ObjectBucket
	if err := c.do(ctx, http.MethodPatch, "/v1/buckets/"+id, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteObjectBucket(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/buckets/"+id, nil, nil)
}

// GetBucketCors reads the CORS rules of a bucket.
func (c *Client) GetBucketCors(ctx context.Context, id string) (*BucketCors, error) {
	var out BucketCors
	if err := c.do(ctx, http.MethodGet, "/v1/buckets/"+id+"/cors", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// PutBucketCors replaces all CORS rules of a bucket.
func (c *Client) PutBucketCors(ctx context.Context, id string, req BucketCorsUpdateRequest) (*BucketCors, error) {
	var out BucketCors
	if err := c.do(ctx, http.MethodPut, "/v1/buckets/"+id+"/cors", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteBucketCors removes all CORS rules of a bucket.
func (c *Client) DeleteBucketCors(ctx context.Context, id, expectedRevision string) error {
	path := "/v1/buckets/" + id + "/cors"
	if expectedRevision != "" {
		path += "?expected_revision=" + url.QueryEscape(expectedRevision)
	}
	return c.do(ctx, http.MethodDelete, path, nil, nil)
}

// GetBucketVersioning reads the versioning of a bucket.
func (c *Client) GetBucketVersioning(ctx context.Context, id string) (*BucketVersioning, error) {
	var out BucketVersioning
	if err := c.do(ctx, http.MethodGet, "/v1/buckets/"+id+"/versioning", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// PutBucketVersioning enables or suspends the versioning of a bucket.
func (c *Client) PutBucketVersioning(ctx context.Context, id string, req BucketVersioningUpdateRequest) (*BucketVersioning, error) {
	var out BucketVersioning
	if err := c.do(ctx, http.MethodPut, "/v1/buckets/"+id+"/versioning", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetObjectBucketCredentials returns the master S3 credentials for the
// tenant in the bucket's region (covers all buckets in that region).
// Requires bucket status == active. Sensitive — handle with care.
func (c *Client) GetObjectBucketCredentials(ctx context.Context, id string) (*ObjectBucketCredentials, error) {
	var out ObjectBucketCredentials
	if err := c.do(ctx, http.MethodGet, "/v1/buckets/"+id+"/credentials", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ─── VM Instances ────────────────────────────────────────────────────────────

func (c *Client) ListVMInstances(ctx context.Context, region string) ([]VMInstance, error) {
	path := "/v1/vm-instances"
	if region != "" {
		path += "?region=" + region
	}
	var out []VMInstance
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) GetVMInstance(ctx context.Context, id string) (*VMInstance, error) {
	var out VMInstance
	if err := c.do(ctx, http.MethodGet, "/v1/vm-instances/"+id, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) CreateVMInstance(ctx context.Context, req VMInstanceCreateRequest) (*VMInstance, error) {
	var out VMInstance
	if err := c.do(ctx, http.MethodPost, "/v1/vm-instances", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) UpdateVMInstance(ctx context.Context, id string, req VMInstanceUpdateRequest) (*VMInstance, error) {
	var out VMInstance
	if err := c.do(ctx, http.MethodPatch, "/v1/vm-instances/"+id, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteVMInstance(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/vm-instances/"+id, nil, nil)
}

// VMInstanceAction — action ∈ {start, stop, shutdown, reboot}.
func (c *Client) VMInstanceAction(ctx context.Context, id, action string) error {
	return c.do(ctx, http.MethodPost, "/v1/vm-instances/"+id+"/actions",
		VMActionRequest{Action: action}, nil)
}

// ResizeVMInstanceDisk grows the VM's root disk. Grow-only — the API
// rejects a diskGB smaller than the current size (#577).
func (c *Client) ResizeVMInstanceDisk(ctx context.Context, id string, diskGB int) (*VMInstance, error) {
	var out VMInstance
	if err := c.do(ctx, http.MethodPost, "/v1/vm-instances/"+id+"/resize-disk",
		VMInstanceResizeDiskRequest{DiskGB: diskGB}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ─── Organizations ───────────────────────────────────────────────────────────

// ListOrganizations returns all organizations accessible to the current
// auth context (owned + invited). For an API key, this lists every org the
// key's tenant has access to — but the active org is determined server-side
// by `api_keys.org_id`.
func (c *Client) ListOrganizations(ctx context.Context) ([]Organization, error) {
	var out []Organization
	if err := c.do(ctx, http.MethodGet, "/v1/orgs", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ─── Load Balancer (Phase 4) ─────────────────────────────────────────────────

func (c *Client) ListLoadBalancers(ctx context.Context, region string) ([]LoadBalancer, error) {
	path := "/v1/load-balancers"
	if region != "" {
		path += "?region=" + region
	}
	var out []LoadBalancer
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) GetLoadBalancer(ctx context.Context, id string) (*LoadBalancer, error) {
	var out LoadBalancer
	if err := c.do(ctx, http.MethodGet, "/v1/load-balancers/"+id, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) CreateLoadBalancer(ctx context.Context, req LoadBalancerCreateRequest) (*LoadBalancer, error) {
	var out LoadBalancer
	if err := c.do(ctx, http.MethodPost, "/v1/load-balancers", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) UpdateLoadBalancer(ctx context.Context, id string, req LoadBalancerUpdateRequest) (*LoadBalancer, error) {
	var out LoadBalancer
	if err := c.do(ctx, http.MethodPatch, "/v1/load-balancers/"+id, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteLoadBalancer(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/load-balancers/"+id, nil, nil)
}

func (c *Client) AttachLoadBalancerPublicIP(ctx context.Context, id string, req LoadBalancerAttachIPRequest) (*LoadBalancer, error) {
	var out LoadBalancer
	if err := c.do(ctx, http.MethodPost, "/v1/load-balancers/"+id+"/attach-ip", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DetachLoadBalancerPublicIP(ctx context.Context, id string) (*LoadBalancer, error) {
	var out LoadBalancer
	if err := c.do(ctx, http.MethodPost, "/v1/load-balancers/"+id+"/detach-ip", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// AddLBBackend adds a backend to an existing listener. Listeners themselves
// can only be created in the initial POST /v1/load-balancers — there is no
// endpoint to create/patch/delete a listener after the LB exists.
func (c *Client) AddLBBackend(ctx context.Context, lbID, listenerID string, req LBBackendCreateRequest) (*LBBackend, error) {
	var out LBBackend
	if err := c.do(ctx, http.MethodPost, "/v1/load-balancers/"+lbID+"/listeners/"+listenerID+"/backends", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) UpdateLBBackend(ctx context.Context, lbID, listenerID, backendID string, req LBBackendUpdateRequest) (*LBBackend, error) {
	var out LBBackend
	if err := c.do(ctx, http.MethodPatch, "/v1/load-balancers/"+lbID+"/listeners/"+listenerID+"/backends/"+backendID, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// RotateLBListenerCert pose un nouveau certificat client sur un listener HTTPS
// existant (#1579) — rotation en place : recréer le listener couperait le trafic.
func (c *Client) RotateLBListenerCert(ctx context.Context, lbID, listenerID string, body ListenerCertificateUpload) (*LoadBalancer, error) {
	var out LoadBalancer
	if err := c.do(ctx, http.MethodPost, "/v1/load-balancers/"+lbID+"/listeners/"+listenerID+"/acme/retry", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) RemoveLBBackend(ctx context.Context, lbID, listenerID, backendID string) error {
	return c.do(ctx, http.MethodDelete, "/v1/load-balancers/"+lbID+"/listeners/"+listenerID+"/backends/"+backendID, nil, nil)
}

// ListLBAcmeDNSProviders returns the supported DNS-01 providers for ACME, keyed
// by provider id (e.g. "cloudflare"), with their label + expected credential
// field names.
func (c *Client) ListLBAcmeDNSProviders(ctx context.Context) (map[string]AcmeDNSProvider, error) {
	out := map[string]AcmeDNSProvider{}
	if err := c.do(ctx, http.MethodGet, "/v1/load-balancers/acme/dns-providers", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ─── Container Scale Set ─────────────────────────────────────────────────────

func (c *Client) ListContainerScaleSets(ctx context.Context, region string) ([]ContainerScaleSet, error) {
	path := "/v1/container-scale-sets"
	if region != "" {
		path += "?region=" + region
	}
	var out []ContainerScaleSet
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) GetContainerScaleSet(ctx context.Context, id string) (*ContainerScaleSet, error) {
	var out ContainerScaleSet
	if err := c.do(ctx, http.MethodGet, "/v1/container-scale-sets/"+id, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) CreateContainerScaleSet(ctx context.Context, req ContainerScaleSetCreateRequest) (*ContainerScaleSet, error) {
	var out ContainerScaleSet
	if err := c.do(ctx, http.MethodPost, "/v1/container-scale-sets", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) UpdateContainerScaleSet(ctx context.Context, id string, req ContainerScaleSetUpdateRequest) (*ContainerScaleSet, error) {
	var out ContainerScaleSet
	if err := c.do(ctx, http.MethodPatch, "/v1/container-scale-sets/"+id, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SetTags replaces every tag of a resource (PUT /v1/tags). Used for resources
// whose PATCH ignores `tags`.
func (c *Client) SetTags(ctx context.Context, resourceType, id string, tags []string) error {
	if tags == nil {
		tags = []string{}
	}
	return c.do(ctx, http.MethodPut, "/v1/tags",
		TagsSetRequest{ResourceType: resourceType, ResourceID: id, Tags: tags}, nil)
}

func (c *Client) DeleteContainerScaleSet(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/container-scale-sets/"+id, nil, nil)
}

// ─── VM Scale Set ────────────────────────────────────────────────────────────

func (c *Client) ListVMScaleSets(ctx context.Context, region string) ([]VMScaleSet, error) {
	path := "/v1/vm-scale-sets"
	if region != "" {
		path += "?region=" + region
	}
	var out []VMScaleSet
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) GetVMScaleSet(ctx context.Context, id string) (*VMScaleSet, error) {
	var out VMScaleSet
	if err := c.do(ctx, http.MethodGet, "/v1/vm-scale-sets/"+id, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) CreateVMScaleSet(ctx context.Context, req VMScaleSetCreateRequest) (*VMScaleSet, error) {
	var out VMScaleSet
	if err := c.do(ctx, http.MethodPost, "/v1/vm-scale-sets", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) UpdateVMScaleSet(ctx context.Context, id string, req VMScaleSetUpdateRequest) (*VMScaleSet, error) {
	var out VMScaleSet
	if err := c.do(ctx, http.MethodPatch, "/v1/vm-scale-sets/"+id, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteVMScaleSet(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/vm-scale-sets/"+id, nil, nil)
}

// ─── K8s Cluster (CLKS — Phase 6) ───────────────────────────────────────────

func (c *Client) ListK8sClusters(ctx context.Context, region string) ([]K8sCluster, error) {
	path := "/v1/k8s/clusters"
	if region != "" {
		path += "?region=" + region
	}
	var out []K8sCluster
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) GetK8sCluster(ctx context.Context, id string) (*K8sCluster, error) {
	var out K8sCluster
	if err := c.do(ctx, http.MethodGet, "/v1/k8s/clusters/"+id, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) CreateK8sCluster(ctx context.Context, req K8sClusterCreateRequest) (*K8sCluster, error) {
	var out K8sCluster
	if err := c.do(ctx, http.MethodPost, "/v1/k8s/clusters", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) UpdateK8sCluster(ctx context.Context, id string, req K8sClusterUpdateRequest) (*K8sCluster, error) {
	var out K8sCluster
	if err := c.do(ctx, http.MethodPatch, "/v1/k8s/clusters/"+id, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteK8sCluster(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/k8s/clusters/"+id, nil, nil)
}

func (c *Client) GetK8sClusterKubeconfig(ctx context.Context, id string) (string, error) {
	var out struct {
		Kubeconfig string `json:"kubeconfig"`
	}
	if err := c.do(ctx, http.MethodGet, "/v1/k8s/clusters/"+id+"/kubeconfig", nil, &out); err != nil {
		return "", err
	}
	return out.Kubeconfig, nil
}

func (c *Client) UpgradeK8sClusterVersion(ctx context.Context, id string, req K8sUpgradeVersionRequest) (*K8sCluster, error) {
	var out K8sCluster
	if err := c.do(ctx, http.MethodPost, "/v1/k8s/clusters/"+id+"/upgrade-version", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) AttachIPToK8sCluster(ctx context.Context, id string, req K8sAttachIPRequest) (*K8sCluster, error) {
	var out K8sCluster
	if err := c.do(ctx, http.MethodPost, "/v1/k8s/clusters/"+id+"/attach-ip", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DetachIPFromK8sCluster(ctx context.Context, id string) (*K8sCluster, error) {
	var out K8sCluster
	if err := c.do(ctx, http.MethodPost, "/v1/k8s/clusters/"+id+"/detach-ip", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListK8sClusterUpgrades — `GET /v1/k8s/clusters/{id}/upgrades`: upgrade
// history, newest first, finished ones included (#2143).
func (c *Client) ListK8sClusterUpgrades(ctx context.Context, id string, limit int) ([]K8sUpgradeOperation, error) {
	var out []K8sUpgradeOperation
	path := fmt.Sprintf("/v1/k8s/clusters/%s/upgrades?limit=%d", id, limit)
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetK8sClusterMaintenance — automatic update settings (#2143). Platform
// defaults when the cluster was never configured.
func (c *Client) GetK8sClusterMaintenance(ctx context.Context, id string) (*K8sMaintenance, error) {
	var out K8sMaintenance
	if err := c.do(ctx, http.MethodGet, "/v1/k8s/clusters/"+id+"/maintenance", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdateK8sClusterMaintenance — partial PUT of the automatic update settings.
func (c *Client) UpdateK8sClusterMaintenance(ctx context.Context, id string, req K8sMaintenanceUpdateRequest) (*K8sMaintenance, error) {
	var out K8sMaintenance
	if err := c.do(ctx, http.MethodPut, "/v1/k8s/clusters/"+id+"/maintenance", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// PutK8sClusterOIDC — configure the SSO OIDC of the apiserver. A changed
// configuration restarts the apiserver: callers send it only on a change.
func (c *Client) PutK8sClusterOIDC(ctx context.Context, id string, req K8sClusterOIDC) (*K8sCluster, error) {
	var out K8sCluster
	if err := c.do(ctx, http.MethodPut, "/v1/k8s/clusters/"+id+"/oidc", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteK8sClusterOIDC — remove the SSO OIDC (idempotent).
func (c *Client) DeleteK8sClusterOIDC(ctx context.Context, id string) (*K8sCluster, error) {
	var out K8sCluster
	if err := c.do(ctx, http.MethodDelete, "/v1/k8s/clusters/"+id+"/oidc", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// PutK8sClusterCustomDNS — replace the custom DNS of the cluster (empty list:
// removal). No restart: CoreDNS reloads it within 2 minutes.
func (c *Client) PutK8sClusterCustomDNS(ctx context.Context, id string, entries []K8sCustomDNSEntry) (*K8sCluster, error) {
	if entries == nil {
		entries = []K8sCustomDNSEntry{}
	}
	var out K8sCluster
	if err := c.do(ctx, http.MethodPut, "/v1/k8s/clusters/"+id+"/custom-dns",
		K8sClusterCustomDNSUpdate{CustomDNS: entries}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ─── K8s Node Pool (sub-resource du cluster) ────────────────────────────────

func (c *Client) ListK8sNodePools(ctx context.Context, clusterID string) ([]K8sNodePool, error) {
	var out []K8sNodePool
	if err := c.do(ctx, http.MethodGet, "/v1/k8s/clusters/"+clusterID+"/node-pools", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) GetK8sNodePool(ctx context.Context, clusterID, poolID string) (*K8sNodePool, error) {
	var out K8sNodePool
	if err := c.do(ctx, http.MethodGet, "/v1/k8s/clusters/"+clusterID+"/node-pools/"+poolID, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) CreateK8sNodePool(ctx context.Context, clusterID string, req K8sNodePoolCreateRequest) (*K8sNodePool, error) {
	var out K8sNodePool
	if err := c.do(ctx, http.MethodPost, "/v1/k8s/clusters/"+clusterID+"/node-pools", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) UpdateK8sNodePool(ctx context.Context, clusterID, poolID string, req K8sNodePoolUpdateRequest) (*K8sNodePool, error) {
	var out K8sNodePool
	if err := c.do(ctx, http.MethodPatch, "/v1/k8s/clusters/"+clusterID+"/node-pools/"+poolID, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// UpgradeK8sNodePool — `POST …/node-pools/{pool_id}/upgrade` (#2143):
// rolling upgrade of this pool's nodes only, tracked as an upgrade operation.
// The target must be above the pool version, <= the control plane and of the
// same minor (422 otherwise).
func (c *Client) UpgradeK8sNodePool(ctx context.Context, clusterID, poolID string, req K8sNodePoolUpgradeRequest) (*K8sNodePool, error) {
	var out K8sNodePool
	if err := c.do(ctx, http.MethodPost, "/v1/k8s/clusters/"+clusterID+"/node-pools/"+poolID+"/upgrade", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteK8sNodePool(ctx context.Context, clusterID, poolID string) error {
	return c.do(ctx, http.MethodDelete, "/v1/k8s/clusters/"+clusterID+"/node-pools/"+poolID, nil, nil)
}

// ─── DB PostgreSQL ──────────────────────────────────────────────────────────

func (c *Client) ListDbPg(ctx context.Context) ([]DbPgInstance, error) {
	var out []DbPgInstance
	if err := c.do(ctx, http.MethodGet, "/v1/db/pg", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) GetDbPg(ctx context.Context, id string) (*DbPgInstance, error) {
	var out DbPgInstance
	if err := c.do(ctx, http.MethodGet, "/v1/db/pg/"+id, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) CreateDbPg(ctx context.Context, req DbPgInstanceCreateRequest) (*DbPgInstance, error) {
	var out DbPgInstance
	if err := c.do(ctx, http.MethodPost, "/v1/db/pg", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteDbPg(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/db/pg/"+id, nil, nil)
}

// UpdateDbPgExtensions changes the extensions allowed on an instance and the
// libraries it preloads. The change is applied asynchronously: the returned
// instance reports `extensions_status = "pending"` until it is in effect.
func (c *Client) UpdateDbPgExtensions(ctx context.Context, id string, req DbPgExtensionsUpdateRequest) (*DbPgInstance, error) {
	var out DbPgInstance
	if err := c.do(ctx, http.MethodPatch, "/v1/db/pg/"+id+"/extensions", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetDbPgExtensionCatalog returns the extension catalog of a major version.
func (c *Client) GetDbPgExtensionCatalog(ctx context.Context, version int) (*DbPgExtensionCatalog, error) {
	var out DbPgExtensionCatalog
	path := fmt.Sprintf("/v1/db/pg/extensions?version=%d", version)
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ─── DB Valkey ──────────────────────────────────────────────────────────────

func (c *Client) ListDbValkey(ctx context.Context) ([]DbValkeyInstance, error) {
	var out []DbValkeyInstance
	if err := c.do(ctx, http.MethodGet, "/v1/db/valkey", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) GetDbValkey(ctx context.Context, id string) (*DbValkeyInstance, error) {
	var out DbValkeyInstance
	if err := c.do(ctx, http.MethodGet, "/v1/db/valkey/"+id, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) CreateDbValkey(ctx context.Context, req DbValkeyInstanceCreateRequest) (*DbValkeyInstance, error) {
	var out DbValkeyInstance
	if err := c.do(ctx, http.MethodPost, "/v1/db/valkey", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteDbValkey(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/db/valkey/"+id, nil, nil)
}

// ─── DB MariaDB ─────────────────────────────────────────────────────────────

func (c *Client) ListDbMysql(ctx context.Context) ([]DbMysqlInstance, error) {
	var out []DbMysqlInstance
	if err := c.do(ctx, http.MethodGet, "/v1/db/mysql", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) GetDbMysql(ctx context.Context, id string) (*DbMysqlInstance, error) {
	var out DbMysqlInstance
	if err := c.do(ctx, http.MethodGet, "/v1/db/mysql/"+id, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) CreateDbMysql(ctx context.Context, req DbMysqlInstanceCreateRequest) (*DbMysqlInstance, error) {
	var out DbMysqlInstance
	if err := c.do(ctx, http.MethodPost, "/v1/db/mysql", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteDbMysql(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/db/mysql/"+id, nil, nil)
}

// ─── DB FerretDB ────────────────────────────────────────────────────────────

func (c *Client) ListDbFerretdb(ctx context.Context) ([]DbFerretdbInstance, error) {
	var out []DbFerretdbInstance
	if err := c.do(ctx, http.MethodGet, "/v1/db/ferretdb", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) GetDbFerretdb(ctx context.Context, id string) (*DbFerretdbInstance, error) {
	var out DbFerretdbInstance
	if err := c.do(ctx, http.MethodGet, "/v1/db/ferretdb/"+id, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) CreateDbFerretdb(ctx context.Context, req DbFerretdbInstanceCreateRequest) (*DbFerretdbInstance, error) {
	var out DbFerretdbInstance
	if err := c.do(ctx, http.MethodPost, "/v1/db/ferretdb", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteDbFerretdb(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/db/ferretdb/"+id, nil, nil)
}

// ─── Organization ──────────────────────────────────────────────────────────

func (c *Client) GetOrganization(ctx context.Context, id string) (*OrganizationResource, error) {
	var out OrganizationResource
	if err := c.do(ctx, http.MethodGet, "/v1/orgs/"+id, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) CreateOrganization(ctx context.Context, req OrganizationCreateRequest) (*OrganizationResource, error) {
	var out OrganizationResource
	if err := c.do(ctx, http.MethodPost, "/v1/orgs", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) UpdateOrganization(ctx context.Context, id string, req OrganizationUpdateRequest) (*OrganizationResource, error) {
	var out OrganizationResource
	if err := c.do(ctx, http.MethodPatch, "/v1/orgs/"+id, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteOrganization(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/orgs/"+id, nil, nil)
}

// ─── API Key ───────────────────────────────────────────────────────────────

func (c *Client) GetApiKey(ctx context.Context, id string) (*ApiKey, error) {
	var out ApiKey
	if err := c.do(ctx, http.MethodGet, "/v1/api-keys/"+id, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) CreateApiKey(ctx context.Context, req ApiKeyCreateRequest) (*ApiKeyCreateResponse, error) {
	var out ApiKeyCreateResponse
	if err := c.do(ctx, http.MethodPost, "/v1/api-keys", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteApiKey(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/api-keys/"+id, nil, nil)
}

// ─── Org Member ────────────────────────────────────────────────────────────

// GetOrgMember reads a member from the organisation list: the API has no
// `GET /v1/members/{id}` route, so the previous direct GET failed on every
// refresh (cetic-cloud-platform#2004). An absent id is reported as a 404 so
// that Read drops the resource from state.
func (c *Client) GetOrgMember(ctx context.Context, id string) (*OrgMember, error) {
	var list []OrgMember
	if err := c.do(ctx, http.MethodGet, "/v1/members", nil, &list); err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].ID == id {
			return &list[i], nil
		}
	}
	return nil, &APIError{StatusCode: http.StatusNotFound, Detail: "membre introuvable",
		Method: http.MethodGet, Path: "/v1/members"}
}

// CreateOrgMember invites a member in the active organisation. The API answers
// `{email, memberships: [...]}` (one membership per organisation), not a bare
// member: decoding it as OrgMember left the id empty.
func (c *Client) CreateOrgMember(ctx context.Context, req OrgMemberCreateRequest) (*OrgMember, error) {
	var out struct {
		Email       string      `json:"email"`
		Memberships []OrgMember `json:"memberships"`
	}
	if err := c.do(ctx, http.MethodPost, "/v1/members", req, &out); err != nil {
		return nil, err
	}
	if len(out.Memberships) == 0 {
		return nil, fmt.Errorf("invitation de %s : réponse sans membership", req.Email)
	}
	return &out.Memberships[0], nil
}

func (c *Client) UpdateOrgMember(ctx context.Context, id string, req OrgMemberUpdateRequest) (*OrgMember, error) {
	var out OrgMember
	if err := c.do(ctx, http.MethodPatch, "/v1/members/"+id, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteOrgMember(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/members/"+id, nil, nil)
}

// ─── VNet Peering ──────────────────────────────────────────────────────────

func (c *Client) GetVnetPeering(ctx context.Context, id string) (*VnetPeering, error) {
	var out VnetPeering
	if err := c.do(ctx, http.MethodGet, "/v1/vnet-peerings/"+id, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) CreateVnetPeering(ctx context.Context, req VnetPeeringCreateRequest) (*VnetPeering, error) {
	var out VnetPeering
	if err := c.do(ctx, http.MethodPost, "/v1/vnet-peerings", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteVnetPeering(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/vnet-peerings/"+id, nil, nil)
}

// ─── VPC Peering ───────────────────────────────────────────────────────────

func (c *Client) GetVpcPeering(ctx context.Context, id string) (*VpcPeering, error) {
	var out VpcPeering
	if err := c.do(ctx, http.MethodGet, "/v1/vpc-peerings/"+id, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) CreateVpcPeering(ctx context.Context, req VpcPeeringCreateRequest) (*VpcPeering, error) {
	var out VpcPeering
	if err := c.do(ctx, http.MethodPost, "/v1/vpc-peerings", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteVpcPeering(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/vpc-peerings/"+id, nil, nil)
}

// ─── Support Ticket ────────────────────────────────────────────────────────

func (c *Client) GetSupportTicket(ctx context.Context, id string) (*SupportTicket, error) {
	var out SupportTicket
	if err := c.do(ctx, http.MethodGet, "/v1/support/tickets/"+id, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CreateSupportTicket opens a ticket. The API answers `{ticket: {...},
// max_priority_allowed, ...}` (TicketGatedResponse): decoding it as a bare
// ticket left the id empty (cetic-cloud-platform#2004).
func (c *Client) CreateSupportTicket(ctx context.Context, req SupportTicketCreateRequest) (*SupportTicketCreated, error) {
	var out SupportTicketCreated
	if err := c.do(ctx, http.MethodPost, "/v1/support/tickets", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SupportTicketCreated is the creation response: the ticket and, when the
// support plan capped the requested priority, what was asked for and why.
type SupportTicketCreated struct {
	Ticket             SupportTicket `json:"ticket"`
	PriorityCappedFrom *string       `json:"priority_capped_from,omitempty"`
	UpgradeMessage     *string       `json:"upgrade_message,omitempty"`
}

// CloseSupportTicket closes a ticket; idempotent on the API side (an already
// closed ticket is returned as is).
func (c *Client) CloseSupportTicket(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodPost, "/v1/support/tickets/"+id+"/close", nil, nil)
}

// ─── Object Storage Keys ──────────────────────────────────────────────────

func (c *Client) CreateObjectStorageKey(ctx context.Context, req ObjectStorageKeyCreateRequest) (*ObjectStorageKey, error) {
	var out ObjectStorageKey
	if err := c.do(ctx, http.MethodPost, "/v1/object-storage/keys", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) GetObjectStorageKey(ctx context.Context, id string) (*ObjectStorageKey, error) {
	var out ObjectStorageKey
	if err := c.do(ctx, http.MethodGet, "/v1/object-storage/keys/"+id, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteObjectStorageKey(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/object-storage/keys/"+id, nil, nil)
}

// ─── Quota Request ─────────────────────────────────────────────────────────

// GetQuotaRequest reads a request from the list: the API has no
// `GET /v1/quotas/requests/{id}` route (cetic-cloud-platform#2004).
func (c *Client) GetQuotaRequest(ctx context.Context, id string) (*QuotaRequest, error) {
	var list []QuotaRequest
	if err := c.do(ctx, http.MethodGet, "/v1/quotas/requests", nil, &list); err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].ID == id {
			return &list[i], nil
		}
	}
	return nil, &APIError{StatusCode: http.StatusNotFound, Detail: "demande de quota introuvable",
		Method: http.MethodGet, Path: "/v1/quotas/requests"}
}

func (c *Client) CreateQuotaRequest(ctx context.Context, req QuotaRequestCreateRequest) (*QuotaRequest, error) {
	var out QuotaRequest
	if err := c.do(ctx, http.MethodPost, "/v1/quotas/requests", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ─── Container Snapshots ─────────────────────────────────────────────────────

func (c *Client) ListContainerSnapshots(ctx context.Context, containerID string) ([]ContainerSnapshot, error) {
	var out []ContainerSnapshot
	if err := c.do(ctx, http.MethodGet, "/v1/containers/"+containerID+"/snapshots", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) CreateContainerSnapshot(ctx context.Context, containerID string, req ContainerSnapshotCreateRequest) (*ContainerSnapshot, error) {
	var out ContainerSnapshot
	if err := c.do(ctx, http.MethodPost, "/v1/containers/"+containerID+"/snapshots", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) GetContainerSnapshot(ctx context.Context, containerID, snapshotID string) (*ContainerSnapshot, error) {
	snaps, err := c.ListContainerSnapshots(ctx, containerID)
	if err != nil {
		return nil, err
	}
	for i := range snaps {
		if snaps[i].ID == snapshotID {
			return &snaps[i], nil
		}
	}
	return nil, &APIError{StatusCode: http.StatusNotFound, Method: "GET", Path: "/v1/containers/" + containerID + "/snapshots/" + snapshotID, Detail: "snapshot not found"}
}

func (c *Client) DeleteContainerSnapshot(ctx context.Context, containerID, snapshotID string) error {
	return c.do(ctx, http.MethodDelete, "/v1/containers/"+containerID+"/snapshots/"+snapshotID, nil, nil)
}

// ─── VM Snapshots ─────────────────────────────────────────────────────────────

func (c *Client) ListVmSnapshots(ctx context.Context, vmID string) ([]VmSnapshot, error) {
	var out []VmSnapshot
	if err := c.do(ctx, http.MethodGet, "/v1/vms/"+vmID+"/snapshots", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) CreateVmSnapshot(ctx context.Context, vmID string, req VmSnapshotCreateRequest) (*VmSnapshot, error) {
	var out VmSnapshot
	if err := c.do(ctx, http.MethodPost, "/v1/vms/"+vmID+"/snapshots", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) GetVmSnapshot(ctx context.Context, vmID, snapshotID string) (*VmSnapshot, error) {
	snaps, err := c.ListVmSnapshots(ctx, vmID)
	if err != nil {
		return nil, err
	}
	for i := range snaps {
		if snaps[i].ID == snapshotID {
			return &snaps[i], nil
		}
	}
	return nil, &APIError{StatusCode: http.StatusNotFound, Method: http.MethodGet, Path: "/v1/vms/" + vmID + "/snapshots/" + snapshotID, Detail: "vm snapshot not found"}
}

func (c *Client) DeleteVmSnapshot(ctx context.Context, vmID, snapshotID string) error {
	return c.do(ctx, http.MethodDelete, "/v1/vms/"+vmID+"/snapshots/"+snapshotID, nil, nil)
}

// ─── VNet IP Reservations ────────────────────────────────────────────────────

func (c *Client) ListVnetIpReservations(ctx context.Context, vnetID string) ([]VnetIpReservation, error) {
	var out []VnetIpReservation
	if err := c.do(ctx, http.MethodGet, "/v1/vnets/"+vnetID+"/ip-reservations", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) CreateVnetIpReservation(ctx context.Context, vnetID string, req VnetIpReservationCreateRequest) (*VnetIpReservation, error) {
	var out VnetIpReservation
	if err := c.do(ctx, http.MethodPost, "/v1/vnets/"+vnetID+"/ip-reservations", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) GetVnetIpReservation(ctx context.Context, vnetID, reservationID string) (*VnetIpReservation, error) {
	items, err := c.ListVnetIpReservations(ctx, vnetID)
	if err != nil {
		return nil, err
	}
	for i := range items {
		if items[i].ID == reservationID {
			return &items[i], nil
		}
	}
	return nil, &APIError{StatusCode: http.StatusNotFound, Method: http.MethodGet, Path: "/v1/vnets/" + vnetID + "/ip-reservations/" + reservationID, Detail: "vnet ip reservation not found"}
}

func (c *Client) DeleteVnetIpReservation(ctx context.Context, vnetID, reservationID string) error {
	return c.do(ctx, http.MethodDelete, "/v1/vnets/"+vnetID+"/ip-reservations/"+reservationID, nil, nil)
}

// ─── VNet Firewall Rules ─────────────────────────────────────────────────────

func (c *Client) ListVnetFirewallRules(ctx context.Context, vnetID string) ([]VnetFirewallRule, error) {
	var out []VnetFirewallRule
	if err := c.do(ctx, http.MethodGet, "/v1/vnets/"+vnetID+"/firewall/rules", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) CreateVnetFirewallRule(ctx context.Context, vnetID string, req VnetFirewallRuleCreateRequest) (*VnetFirewallRule, error) {
	var out VnetFirewallRule
	if err := c.do(ctx, http.MethodPost, "/v1/vnets/"+vnetID+"/firewall/rules", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) GetVnetFirewallRule(ctx context.Context, vnetID, ruleID string) (*VnetFirewallRule, error) {
	rules, err := c.ListVnetFirewallRules(ctx, vnetID)
	if err != nil {
		return nil, err
	}
	for i := range rules {
		if rules[i].ID == ruleID {
			return &rules[i], nil
		}
	}
	return nil, &APIError{StatusCode: http.StatusNotFound, Method: http.MethodGet, Path: "/v1/vnets/" + vnetID + "/firewall/rules/" + ruleID, Detail: "vnet firewall rule not found"}
}

func (c *Client) DeleteVnetFirewallRule(ctx context.Context, vnetID, ruleID string) error {
	return c.do(ctx, http.MethodDelete, "/v1/vnets/"+vnetID+"/firewall/rules/"+ruleID, nil, nil)
}

// ─── Polling helper ──────────────────────────────────────────────────────────

// PollFunc returns (done, err). When done is true OR err is non-nil, polling stops.
type PollFunc func(ctx context.Context) (bool, error)

// Poll runs fn every interval until it returns done=true, or until timeout.
// Used for VPC/VNet status polling after create.
func Poll(ctx context.Context, interval, timeout time.Duration, fn PollFunc) error {
	deadline := time.Now().Add(timeout)
	for {
		done, err := fn(ctx)
		if err != nil {
			return err
		}
		if done {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("polling timeout after %s", timeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
		}
	}
}

// ListLxcTemplates returns the container template catalog (active templates only).
// GET /v1/templates — no auth required (public catalog).
func (c *Client) ListLxcTemplates(ctx context.Context) ([]LxcTemplate, error) {
	var out []LxcTemplate
	if err := c.do(ctx, http.MethodGet, "/v1/templates", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ListQemuTemplates returns the VM template catalog (filtered to client-usable
// templates, excludes ccks-* internal kubernetes images).
// GET /v1/qemu-templates — no auth required.
func (c *Client) ListQemuTemplates(ctx context.Context) ([]QemuTemplate, error) {
	var out []QemuTemplate
	if err := c.do(ctx, http.MethodGet, "/v1/qemu-templates", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ListDbPlans returns the DB plan catalog. If engine != "", filters to that engine.
// GET /v1/db/plans?engine=<engine>
func (c *Client) ListDbPlans(ctx context.Context, engine string) ([]DbPlan, error) {
	path := "/v1/db/plans"
	if engine != "" {
		path += "?engine=" + url.QueryEscape(engine)
	}
	var out []DbPlan
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ListDbEngineVersions returns the DB engine version catalog. If engine != "",
// filters to that engine.
// GET /v1/db/engine-versions?engine=<engine>
func (c *Client) ListDbEngineVersions(ctx context.Context, engine string) ([]DbEngineVersion, error) {
	path := "/v1/db/engine-versions"
	if engine != "" {
		path += "?engine=" + url.QueryEscape(engine)
	}
	var out []DbEngineVersion
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ListK8sTemplates returns the K8s node OS template catalog.
// GET /v1/k8s/templates
func (c *Client) ListK8sTemplates(ctx context.Context) ([]K8sTemplate, error) {
	var out []K8sTemplate
	if err := c.do(ctx, http.MethodGet, "/v1/k8s/templates", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ListCustomTemplates returns the tenant's custom templates.
// GET /v1/custom-templates
func (c *Client) ListCustomTemplates(ctx context.Context) ([]CustomTemplate, error) {
	var out []CustomTemplate
	if err := c.do(ctx, http.MethodGet, "/v1/custom-templates", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetCustomTemplate returns a single custom template by id.
// GET /v1/custom-templates/{id}
func (c *Client) GetCustomTemplate(ctx context.Context, id string) (*CustomTemplate, error) {
	var out CustomTemplate
	if err := c.do(ctx, http.MethodGet, "/v1/custom-templates/"+id, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CreateCustomTemplateFromContainer triggers async snapshot of the given container
// into a new custom template.
// POST /v1/custom-templates/from-container/{container_id}
func (c *Client) CreateCustomTemplateFromContainer(ctx context.Context, containerID string, req CustomTemplateCreateRequest) (*CustomTemplate, error) {
	var out CustomTemplate
	if err := c.do(ctx, http.MethodPost, "/v1/custom-templates/from-container/"+containerID, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CreateCustomTemplateFromVm triggers async snapshot of the given VM into a new
// custom template.
// POST /v1/custom-templates/from-vm/{vm_id}
func (c *Client) CreateCustomTemplateFromVm(ctx context.Context, vmID string, req CustomTemplateCreateRequest) (*CustomTemplate, error) {
	var out CustomTemplate
	if err := c.do(ctx, http.MethodPost, "/v1/custom-templates/from-vm/"+vmID, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdateCustomTemplate updates name / description (only).
// PATCH /v1/custom-templates/{id}
func (c *Client) UpdateCustomTemplate(ctx context.Context, id string, req CustomTemplateUpdateRequest) (*CustomTemplate, error) {
	var out CustomTemplate
	if err := c.do(ctx, http.MethodPatch, "/v1/custom-templates/"+id, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteCustomTemplate removes a custom template.
// DELETE /v1/custom-templates/{id}
func (c *Client) DeleteCustomTemplate(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/custom-templates/"+id, nil, nil)
}

// ─── Clés S3 scopées par bucket (#78) ────────────────────────────────────────

func (c *Client) CreateBucketKey(ctx context.Context, bucketID string, req BucketKeyCreateRequest) (*BucketKey, error) {
	var out BucketKey
	if err := c.do(ctx, http.MethodPost, "/v1/buckets/"+bucketID+"/keys", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) GetBucketKey(ctx context.Context, bucketID, keyID string) (*BucketKey, error) {
	var out BucketKey
	if err := c.do(ctx, http.MethodGet, "/v1/buckets/"+bucketID+"/keys/"+keyID, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) UpdateBucketKey(ctx context.Context, bucketID, keyID string, req BucketKeyPatchRequest) (*BucketKey, error) {
	var out BucketKey
	if err := c.do(ctx, http.MethodPatch, "/v1/buckets/"+bucketID+"/keys/"+keyID, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteBucketKey révoque la clé. L'API ne la supprime pas : elle pose
// `revoked_at`, et la clé reste listée. C'est voulu — une trace d'audit — mais
// cela veut dire qu'un `GET` après suppression réussit encore.
func (c *Client) DeleteBucketKey(ctx context.Context, bucketID, keyID string) error {
	return c.do(ctx, http.MethodDelete, "/v1/buckets/"+bucketID+"/keys/"+keyID, nil, nil)
}
