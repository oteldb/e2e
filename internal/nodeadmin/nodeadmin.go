// Package nodeadmin is a thin client for an oteldb node's admin API (`/api/v1/storage`), which
// reports the embedded storage engine's per-shard state and the cluster's part-mirroring activity.
//
// The admin listener (:8090) is deliberately not published on the operator's client Service, so the
// suite port-forwards to an individual pod. That is exactly what these specs want: the questions it
// answers — did *this* node flush parts, did *this* node mirror a peer's — are per-node, and a
// Service-level view would hide them behind the read fan-out.
package nodeadmin

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Port is the oteldb admin API bind inside the container.
const Port = 8090

// Storage is the subset of GET /api/v1/storage the suite asserts on.
type Storage struct {
	StorageEnabled bool `json:"storage_enabled"`
	Engine         struct {
		Tenants []Tenant `json:"tenants"`
		Cluster Cluster  `json:"cluster"`
	} `json:"engine"`
}

// Tenant is one shard's state on this node ("default/_s0" is tenant "default", shard 0).
type Tenant struct {
	Tenant  string   `json:"tenant"`
	Signals []Signal `json:"signals"`
}

// Signal is one signal's engine state within a shard.
type Signal struct {
	Signal    string `json:"signal"`
	Series    int64  `json:"series"`
	HeadItems int64  `json:"head_items"`
	// Parts counts the flushed, durable parts this node holds locally. It is the observable that
	// distinguishes "the node has the data" from "a peer answers for it".
	Parts int64 `json:"parts"`
}

// Cluster is this node's view of the storage cluster.
type Cluster struct {
	Self string `json:"self"`
	// Members is the ring membership as this node sees it.
	Members []Member `json:"members"`
	Owned   []string `json:"owned"`
	// PartSync is reported only when the node runs with cluster.private_backend set: the stats
	// live on the shared-nothing part mirror, so a nil here means the node believes its backend is
	// a store its peers can read, and cluster/partsync never runs.
	PartSync *PartSync `json:"part_sync"`
}

// Member is one ring member.
type Member struct {
	ID   string `json:"id"`
	Addr string `json:"addr"`
	Zone string `json:"zone"`
}

// PartSync is the cumulative shared-nothing part-mirroring activity of this node.
type PartSync struct {
	Passes      int64 `json:"passes"`
	Mirrored    int64 `json:"mirrored"`
	Copied      int64 `json:"copied"`
	CopiedBytes int64 `json:"copied_bytes"`
	Pruned      int64 `json:"pruned"`
	Errors      int64 `json:"errors"`
}

// Client reads one node's admin API over a port-forwarded authority ("127.0.0.1:<port>").
type Client struct {
	HTTP *http.Client
	Base string
}

// NewClient returns a Client for a port-forwarded admin authority.
func NewClient(base string) *Client {
	return &Client{HTTP: &http.Client{Timeout: 15 * time.Second}, Base: base}
}

// Storage fetches GET /api/v1/storage.
func (c *Client) Storage(ctx context.Context) (Storage, error) {
	var out Storage
	u := fmt.Sprintf("http://%s/api/v1/storage", c.Base)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return out, err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return out, fmt.Errorf("GET %s -> %d: %s", u, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return out, fmt.Errorf("decode %s: %w (body: %s)", u, err, string(body))
	}
	return out, nil
}

// PartsFor totals the flushed parts this node holds for a signal across every shard.
func (s Storage) PartsFor(signal string) int64 {
	var n int64
	for _, t := range s.Engine.Tenants {
		for _, sig := range t.Signals {
			if sig.Signal == signal {
				n += sig.Parts
			}
		}
	}
	return n
}

// Shards returns the shard identifiers this node holds an engine for.
func (s Storage) Shards() []string {
	out := make([]string, 0, len(s.Engine.Tenants))
	for _, t := range s.Engine.Tenants {
		out = append(out, t.Tenant)
	}
	return out
}
