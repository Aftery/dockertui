package dockerx

import (
	"context"
	"fmt"
	"sort"

	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/network"
)

// ListNetworks returns all networks known to the daemon mapped into
// UI-friendly summaries, sorted by name.
func (c *sdkClient) ListNetworks(ctx context.Context) ([]NetworkSummary, error) {
	raw, err := c.sdk.NetworkList(ctx, network.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list networks (%s): %w", c.endpoint, err)
	}

	out := make([]NetworkSummary, 0, len(raw))
	for _, item := range raw {
		out = append(out, mapNetworkSummary(item))
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// NetworkRemove deletes a network by ID or name.
func (c *sdkClient) NetworkRemove(ctx context.Context, id string) error {
	if err := c.sdk.NetworkRemove(ctx, id); err != nil {
		return fmt.Errorf("remove network %s (%s): %w", id, c.endpoint, err)
	}
	return nil
}

// NetworkPrune removes unused networks and reports how many were deleted.
func (c *sdkClient) NetworkPrune(ctx context.Context) (PruneReport, error) {
	report, err := c.sdk.NetworksPrune(ctx, filters.NewArgs())
	if err != nil {
		return PruneReport{}, fmt.Errorf("prune networks (%s): %w", c.endpoint, err)
	}
	return PruneReport{ItemsDeleted: len(report.NetworksDeleted)}, nil
}

// NetworkCreate creates a network and returns its mapped summary. The Engine
// create endpoint only returns an ID, so the summary is completed with an
// inspect call to fill Scope/Attachable/Containers for the returned DTO.
func (c *sdkClient) NetworkCreate(ctx context.Context, name, driver string, internal bool, labels map[string]string) (NetworkSummary, error) {
	resp, err := c.sdk.NetworkCreate(ctx, name, network.CreateOptions{
		Driver:   driver,
		Internal: internal,
		Labels:   labels,
	})
	if err != nil {
		return NetworkSummary{}, fmt.Errorf("create network %s (%s): %w", name, c.endpoint, err)
	}

	// The list endpoint omits Containers but inspect populates it, so use
	// inspect for a complete summary. If inspect fails, fall back to the
	// minimal identity from the create response rather than losing the ID.
	raw, err := c.sdk.NetworkInspect(ctx, resp.ID, network.InspectOptions{})
	if err != nil {
		return NetworkSummary{
			ID:         resp.ID,
			ShortID:    shortID(resp.ID),
			Name:       name,
			Driver:     driver,
			Internal:   internal,
			Containers: -1,
		}, nil
	}
	return mapNetworkSummary(raw), nil
}

// mapNetworkSummary converts a network summary into a UI-facing DTO.
//
// The Engine API only populates Containers for per-network inspect calls; the
// list endpoint omits it entirely. A nil map therefore means "unknown", which is
// reported as unavailableMetric (-1) rather than a misleading zero.
func mapNetworkSummary(item network.Summary) NetworkSummary {
	containers := -1
	if item.Containers != nil {
		containers = len(item.Containers)
	}

	return NetworkSummary{
		ID:         item.ID,
		ShortID:    shortID(item.ID),
		Name:       item.Name,
		Driver:     item.Driver,
		Scope:      item.Scope,
		Internal:   item.Internal,
		Attachable: item.Attachable,
		Containers: containers,
	}
}
