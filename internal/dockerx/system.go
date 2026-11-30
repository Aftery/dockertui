package dockerx

import (
	"context"
	"fmt"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/build"
	"github.com/docker/docker/api/types/filters"
)

// pruneResourceKeys are the PerResource/Errs map keys, matching the resource
// class the daemon exposes for each prune endpoint.
const (
	pruneKeyContainers = "containers"
	pruneKeyImages     = "images"
	pruneKeyNetworks   = "networks"
	pruneKeyVolumes    = "volumes"
	pruneKeyBuildCache = "buildcache"
)

// SystemPrune runs the selected resource prunes sequentially. A failure on one
// resource never aborts the others: successful counts and reclaimed space are
// aggregated in the report while per-resource failures are recorded in Errs.
func (c *sdkClient) SystemPrune(ctx context.Context, opts SystemPruneOptions) (SystemPruneReport, error) {
	report := SystemPruneReport{
		PerResource: make(map[string]PruneReport),
		Errs:        make(map[string]error),
	}

	if opts.Containers {
		c.pruneContainers(ctx, &report)
	}
	if opts.Images {
		c.pruneImages(ctx, &report)
	}
	if opts.Networks {
		c.pruneNetworks(ctx, &report)
	}
	if opts.Volumes {
		c.pruneVolumes(ctx, &report)
	}
	if opts.BuildCache {
		c.pruneBuildCache(ctx, &report)
	}

	return report, nil
}

func (c *sdkClient) pruneContainers(ctx context.Context, report *SystemPruneReport) {
	raw, err := c.sdk.ContainersPrune(ctx, filters.NewArgs())
	if err != nil {
		report.Errs[pruneKeyContainers] = fmt.Errorf("prune containers (%s): %w", c.endpoint, err)
		return
	}
	pr := PruneReport{ItemsDeleted: len(raw.ContainersDeleted), SpaceReclaimed: raw.SpaceReclaimed}
	report.ContainersDeleted = pr.ItemsDeleted
	report.SpaceReclaimed += pr.SpaceReclaimed
	report.PerResource[pruneKeyContainers] = pr
}

func (c *sdkClient) pruneImages(ctx context.Context, report *SystemPruneReport) {
	raw, err := c.sdk.ImagesPrune(ctx, filters.NewArgs())
	if err != nil {
		report.Errs[pruneKeyImages] = fmt.Errorf("prune images (%s): %w", c.endpoint, err)
		return
	}
	pr := PruneReport{ItemsDeleted: len(raw.ImagesDeleted), SpaceReclaimed: raw.SpaceReclaimed}
	report.ImagesDeleted = pr.ItemsDeleted
	report.SpaceReclaimed += pr.SpaceReclaimed
	report.PerResource[pruneKeyImages] = pr
}

func (c *sdkClient) pruneNetworks(ctx context.Context, report *SystemPruneReport) {
	raw, err := c.sdk.NetworksPrune(ctx, filters.NewArgs())
	if err != nil {
		report.Errs[pruneKeyNetworks] = fmt.Errorf("prune networks (%s): %w", c.endpoint, err)
		return
	}
	pr := PruneReport{ItemsDeleted: len(raw.NetworksDeleted)}
	report.NetworksDeleted = pr.ItemsDeleted
	report.PerResource[pruneKeyNetworks] = pr
}

func (c *sdkClient) pruneVolumes(ctx context.Context, report *SystemPruneReport) {
	raw, err := c.sdk.VolumesPrune(ctx, filters.NewArgs())
	if err != nil {
		report.Errs[pruneKeyVolumes] = fmt.Errorf("prune volumes (%s): %w", c.endpoint, err)
		return
	}
	pr := PruneReport{ItemsDeleted: len(raw.VolumesDeleted), SpaceReclaimed: raw.SpaceReclaimed}
	report.VolumesDeleted = pr.ItemsDeleted
	report.SpaceReclaimed += pr.SpaceReclaimed
	report.PerResource[pruneKeyVolumes] = pr
}

func (c *sdkClient) pruneBuildCache(ctx context.Context, report *SystemPruneReport) {
	raw, err := c.sdk.BuildCachePrune(ctx, build.CachePruneOptions{})
	if err != nil {
		report.Errs[pruneKeyBuildCache] = fmt.Errorf("prune build cache (%s): %w", c.endpoint, err)
		return
	}
	var pr PruneReport
	if raw != nil {
		pr = PruneReport{ItemsDeleted: len(raw.CachesDeleted), SpaceReclaimed: raw.SpaceReclaimed}
	}
	report.BuildCacheDeleted = pr.ItemsDeleted
	report.SpaceReclaimed += pr.SpaceReclaimed
	report.PerResource[pruneKeyBuildCache] = pr
}

// DiskUsage wraps the /system/df endpoint and maps images, containers and
// volumes into the UI-facing DTOs. Volume UsageData (Size/RefCount) is only
// populated by this endpoint, so this is the one path that fills those fields.
func (c *sdkClient) DiskUsage(ctx context.Context) (DiskUsageReport, error) {
	raw, err := c.sdk.DiskUsage(ctx, types.DiskUsageOptions{})
	if err != nil {
		return DiskUsageReport{}, fmt.Errorf("disk usage (%s): %w", c.endpoint, err)
	}

	report := DiskUsageReport{LayersSize: raw.LayersSize}

	report.Images = make([]ImageSummary, 0, len(raw.Images))
	for _, item := range raw.Images {
		if item == nil {
			continue
		}
		report.Images = append(report.Images, mapImageSummary(*item))
	}

	report.Containers = make([]ContainerSummary, 0, len(raw.Containers))
	for _, item := range raw.Containers {
		if item == nil {
			continue
		}
		report.Containers = append(report.Containers, mapContainerSummary(*item))
	}

	report.Volumes = make([]VolumeSummary, 0, len(raw.Volumes))
	for _, item := range raw.Volumes {
		if item == nil {
			continue
		}
		report.Volumes = append(report.Volumes, mapVolumeSummary(*item))
	}

	return report, nil
}
