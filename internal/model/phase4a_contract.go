package model

import (
	"context"
	"io"

	"github.com/aftery/dockertui/internal/dockerx"
)

// Phase 4A contract types are aliases of the dockerx DTOs so the model can use
// them directly. They exist here (rather than importing dockerx at every call
// site) purely as short, stable local names.

// Phase 4A contract aliases re-exported from dockerx for the model layer.
type SystemPruneOptions = dockerx.SystemPruneOptions
type SystemPruneReport = dockerx.SystemPruneReport
type DiskUsageReport = dockerx.DiskUsageReport
type ImageBuildOptions = dockerx.ImageBuildOptions
type BuildProgress = dockerx.BuildProgress

// Narrow capability interfaces used to dispatch from dockerx.Client via a type
// assertion. This keeps the model robust even if a test or future client lacks a
// method, and lets each Phase 4A feature degrade with a clear error instead of a
// nil-pointer panic.
type systemPruner interface {
	SystemPrune(ctx context.Context, opts SystemPruneOptions) (SystemPruneReport, error)
}

type networkCreator interface {
	NetworkCreate(ctx context.Context, name, driver string, internal bool, labels map[string]string) (dockerx.NetworkSummary, error)
}

type volumeCreator interface {
	VolumeCreate(ctx context.Context, name, driver string, labels map[string]string) (dockerx.VolumeSummary, error)
}

// containerCreator creates a container from an image and starts it, matching
// the "docker run -d" semantics the Images tab exposes.
type containerCreator interface {
	ContainerCreate(ctx context.Context, opts dockerx.ContainerCreateOptions) (dockerx.ContainerSummary, error)
	ContainerStart(ctx context.Context, id string) error
}

type imageBuilder interface {
	ImageBuild(ctx context.Context, tarContext io.Reader, opts ImageBuildOptions) (<-chan BuildProgress, context.CancelFunc, error)
}

type imageTagger interface {
	ImageTag(ctx context.Context, source, target string) error
}

type diskUsageProvider interface {
	DiskUsage(ctx context.Context) (DiskUsageReport, error)
}

// tarBuildContext turns a build context directory into a tar stream handed to
// ImageBuild. The default is a minimal, safe implementation in this package
// (archive/tar, no symlink escapes). The backend may replace it at init time
// with dockerx.BuildContextTar(dir) once that helper exists.
var tarBuildContext = func(dir string) (io.ReadCloser, error) {
	return buildContextTar(dir)
}
