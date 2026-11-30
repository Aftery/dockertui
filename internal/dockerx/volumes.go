package dockerx

import (
	"context"
	"fmt"
	"maps"
	"sort"

	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/volume"
)

// unavailableMetric is the sentinel reported by the daemon when a value could
// not be calculated (e.g. volume usage data outside of /system/df).
const unavailableMetric = int64(-1)

// ListVolumes returns all volumes known to the daemon mapped into UI-friendly
// summaries, sorted by name.
//
// The daemon may return warnings alongside the list (for example when a volume
// driver fails); those are not fatal and the successfully gathered volumes are
// still returned.
func (c *sdkClient) ListVolumes(ctx context.Context) ([]VolumeSummary, error) {
	resp, err := c.sdk.VolumeList(ctx, volume.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list volumes (%s): %w", c.endpoint, err)
	}

	out := make([]VolumeSummary, 0, len(resp.Volumes))
	for _, item := range resp.Volumes {
		if item == nil {
			continue
		}
		out = append(out, mapVolumeSummary(*item))
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// VolumeRemove deletes a volume by name, optionally forcing removal.
func (c *sdkClient) VolumeRemove(ctx context.Context, name string, force bool) error {
	if err := c.sdk.VolumeRemove(ctx, name, force); err != nil {
		return fmt.Errorf("remove volume %s (%s): %w", name, c.endpoint, err)
	}
	return nil
}

// VolumePrune removes unused volumes and reports deleted count/space reclaimed.
func (c *sdkClient) VolumePrune(ctx context.Context) (PruneReport, error) {
	report, err := c.sdk.VolumesPrune(ctx, filters.NewArgs())
	if err != nil {
		return PruneReport{}, fmt.Errorf("prune volumes (%s): %w", c.endpoint, err)
	}
	return PruneReport{
		ItemsDeleted:   len(report.VolumesDeleted),
		SpaceReclaimed: report.SpaceReclaimed,
	}, nil
}

// VolumeCreate creates a volume and returns its mapped summary.
func (c *sdkClient) VolumeCreate(ctx context.Context, name, driver string, labels map[string]string) (VolumeSummary, error) {
	raw, err := c.sdk.VolumeCreate(ctx, volume.CreateOptions{
		Name:   name,
		Driver: driver,
		Labels: labels,
	})
	if err != nil {
		return VolumeSummary{}, fmt.Errorf("create volume %s (%s): %w", name, c.endpoint, err)
	}
	return mapVolumeSummary(raw), nil
}

func mapVolumeSummary(item volume.Volume) VolumeSummary {
	summary := VolumeSummary{
		Name:       item.Name,
		Driver:     item.Driver,
		Mountpoint: item.Mountpoint,
		Scope:      item.Scope,
		CreatedAt:  item.CreatedAt,
		SizeBytes:  unavailableMetric,
		RefCount:   unavailableMetric,
		Labels:     maps.Clone(item.Labels),
	}

	// UsageData is only populated by /system/df, so it is usually nil here.
	if item.UsageData != nil {
		summary.SizeBytes = item.UsageData.Size
		summary.RefCount = item.UsageData.RefCount
	}
	return summary
}
