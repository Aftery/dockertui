// Package dockerx wraps the official Docker Go SDK behind domain DTOs and a
// mockable Client interface so UI layers never depend directly on Docker SDK types.
package dockerx

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/aftery/dockertui/internal/config"
	"github.com/containerd/errdefs"
	"github.com/docker/docker/client"
)

// PortBinding represents a container port mapping.
type PortBinding struct {
	IP          string
	PrivatePort uint16
	PublicPort  uint16
	Type        string
}

// ContainerSummary is the UI-facing representation of a Docker container in list views.
type ContainerSummary struct {
	ID      string
	ShortID string
	Name    string
	Image   string
	State   string
	Status  string
	Ports   []PortBinding
	Created time.Time
}

// ContainerCreateOptions configures creating a container from an image.
type ContainerCreateOptions struct {
	Name          string // empty = daemon-generated
	ImageRef      string
	Env           []string // "KEY=VALUE"
	Ports         []PortMapping
	Mounts        []MountSpec
	RestartPolicy string // empty = "no"; accepts "on-failure:N"
	Network       string // empty = daemon default
	Entrypoint    []string
}

// PortMapping is one published port. An empty HostPort asks the daemon for a
// random host port; an empty Protocol defaults to tcp.
type PortMapping struct {
	HostPort      string
	ContainerPort string
	Protocol      string
}

// MountSpec is one bind mount or named volume. ReadOnly appends ":ro".
type MountSpec struct {
	Source   string
	Target   string
	ReadOnly bool
}

// LogStreamKind identifies the output stream a log line originated from.
type LogStreamKind string

// Stream kinds returned by the log stream.
const (
	StreamStdout LogStreamKind = "stdout"
	StreamStderr LogStreamKind = "stderr"
	StreamTTY    LogStreamKind = "tty"
)

// LogLine represents a single sanitized line from a container log stream.
type LogLine struct {
	Stream    LogStreamKind
	Text      string
	Timestamp time.Time
}

// LogOptions configures container log retrieval and streaming.
type LogOptions struct {
	Follow     bool
	Tail       string
	Timestamps bool
}

// StatsSample represents a single computed resource usage sample for a container.
type StatsSample struct {
	CPUPercent    float64
	MemUsageBytes uint64
	MemLimitBytes uint64
	MemPercent    float64
	NetRxBytes    uint64
	NetTxBytes    uint64
	BlockRead     uint64
	BlockWrite    uint64
	PIDs          uint64
	Timestamp     time.Time
}

// MountInfo describes a filesystem mount attached to a container.
type MountInfo struct {
	Type        string
	Source      string
	Destination string
	Mode        string
	RW          bool
}

// ContainerDetail is the UI-facing representation of a Docker container inspection.
type ContainerDetail struct {
	ID           string
	ShortID      string
	Name         string
	Image        string
	State        string
	Status       string
	Created      string
	StartedAt    string
	RestartCount int
	Platform     string
	Command      string
	Entrypoint   string
	WorkingDir   string
	TTY          bool
	Ports        []PortBinding
	IPAddress    string
	Networks     []string
	Env          []string
	Mounts       []MountInfo
	Labels       map[string]string
}

// ImageSummary is the UI-facing representation of a Docker image.
type ImageSummary struct {
	ID         string   // full sha256:... digest
	ShortID    string   // 12 hex chars, no "sha256:" prefix
	RepoTags   []string // e.g. ["redis:latest", "myrepo/app:1.2"]
	Size       int64
	Created    time.Time
	Containers int64 // -1 when the daemon did not calculate it
	Dangling   bool
}

// NetworkSummary is the UI-facing representation of a Docker network.
type NetworkSummary struct {
	ID         string
	ShortID    string
	Name       string
	Driver     string
	Scope      string
	Internal   bool
	Attachable bool
	Containers int
}

// VolumeSummary is the UI-facing representation of a Docker volume.
type VolumeSummary struct {
	Name       string
	Driver     string
	Mountpoint string
	Scope      string
	CreatedAt  string
	SizeBytes  int64 // from UsageData.Size, -1 when unavailable
	RefCount   int64 // from UsageData.RefCount, -1 when unavailable
	Labels     map[string]string
}

// PruneReport summarises a prune operation.
type PruneReport struct {
	ItemsDeleted   int
	SpaceReclaimed uint64
}

// PullProgress is a single decoded image-pull progress event.
type PullProgress struct {
	Status  string // e.g. "Downloading", "Extracting", "Pull complete"
	ID      string // layer id, may be empty
	Current int64
	Total   int64
	Done    bool // true for the final event
	Err     error
}

// SystemPruneOptions controls which resource classes are reclaimed.
type SystemPruneOptions struct {
	Containers bool
	Images     bool
	Networks   bool
	Volumes    bool
	BuildCache bool
}

// SystemPruneReport is the aggregate result of a system prune. Per-resource
// sub-reports and Errs let the UI show partial success instead of hiding one
// failure.
type SystemPruneReport struct {
	ContainersDeleted int
	ImagesDeleted     int
	NetworksDeleted   int
	VolumesDeleted    int
	BuildCacheDeleted int
	SpaceReclaimed    uint64
	PerResource       map[string]PruneReport
	Errs              map[string]error
}

// DiskUsageReport is the mapped /system/df result.
type DiskUsageReport struct {
	LayersSize int64
	Images     []ImageSummary
	Containers []ContainerSummary
	Volumes    []VolumeSummary
}

// ImageBuildOptions configures an image build.
type ImageBuildOptions struct {
	Tags       []string
	Dockerfile string
	NoCache    bool
	PullParent bool
	Labels     map[string]string
	BuildArgs  map[string]string
}

// BuildProgress is a single decoded image-build progress event.
type BuildProgress struct {
	Status  string
	ID      string
	Current int64
	Total   int64
	Done    bool
	Err     error
}

// Client defines the Docker operations exposed to the TUI layer.
type Client interface {
	Ping(ctx context.Context) error
	Events(ctx context.Context) (<-chan DockerEvent, <-chan error, error)
	ListContainers(ctx context.Context, all bool) ([]ContainerSummary, error)
	ContainerStart(ctx context.Context, id string) error
	ContainerStop(ctx context.Context, id string, timeout *int) error
	ContainerRestart(ctx context.Context, id string, timeout *int) error
	ContainerRemove(ctx context.Context, id string, force bool) error
	ContainerInspect(ctx context.Context, id string) (ContainerDetail, error)
	ContainerCreate(ctx context.Context, opts ContainerCreateOptions) (ContainerSummary, error)
	ContainerLogs(ctx context.Context, id string, opts LogOptions) (io.ReadCloser, bool, error) // bool = isTTY
	ContainerStats(ctx context.Context, id string, stream bool) (io.ReadCloser, error)
	// Exec attaches a live exec session; ExecCommand runs one without a TTY.
	Exec(ctx context.Context, containerID string, opts ExecOptions) (ExecSession, io.ReadWriteCloser, error)
	ExecCommand(ctx context.Context, containerID string, opts ExecOptions) (ExecResult, error)

	ListImages(ctx context.Context) ([]ImageSummary, error)
	ImageRemove(ctx context.Context, id string, force, pruneChildren bool) ([]string, error)
	ImagePrune(ctx context.Context) (PruneReport, error)
	ImagePull(ctx context.Context, ref string) (<-chan PullProgress, context.CancelFunc, error)

	ListNetworks(ctx context.Context) ([]NetworkSummary, error)
	NetworkRemove(ctx context.Context, id string) error
	NetworkPrune(ctx context.Context) (PruneReport, error)

	ListVolumes(ctx context.Context) ([]VolumeSummary, error)
	VolumeRemove(ctx context.Context, name string, force bool) error
	VolumePrune(ctx context.Context) (PruneReport, error)

	SystemPrune(ctx context.Context, opts SystemPruneOptions) (SystemPruneReport, error)
	NetworkCreate(ctx context.Context, name, driver string, internal bool, labels map[string]string) (NetworkSummary, error)
	VolumeCreate(ctx context.Context, name, driver string, labels map[string]string) (VolumeSummary, error)
	ImageBuild(ctx context.Context, tarContext io.Reader, opts ImageBuildOptions) (<-chan BuildProgress, context.CancelFunc, error)
	ImageTag(ctx context.Context, source, target string) error
	DiskUsage(ctx context.Context) (DiskUsageReport, error)

	Endpoint() string
	Close() error
}

// IsNotFound reports whether err represents a missing Docker resource.
func IsNotFound(err error) bool {
	if err == nil {
		return false
	}
	return errdefs.IsNotFound(err)
}

// Options configures construction of a Docker Client.
type Options struct {
	Host       config.HostConfig
	UseEnv     bool
	HTTPClient *http.Client
}

type sdkClient struct {
	sdk      *client.Client
	endpoint string
}

// New constructs a Docker Client from Options.
// Configured hosts never mix in client.FromEnv so host-level environment variables
// such as DOCKER_TLS_VERIFY cannot leak into explicit config entries.
func New(opts Options) (Client, error) {
	sdkOpts := []client.Opt{
		client.WithAPIVersionNegotiation(),
	}

	if opts.UseEnv {
		sdkOpts = append(sdkOpts, client.FromEnv)
	} else {
		if opts.Host.URL != "" {
			sdkOpts = append(sdkOpts, client.WithHost(opts.Host.URL))
		}
		// TLS only applies to remote tcp:// daemons. Applying it to a local unix
		// socket or npipe makes the SDK fail while loading certificates.
		if opts.Host.TLS && isRemoteHost(opts.Host.URL) {
			sdkOpts = append(sdkOpts, client.WithTLSClientConfig(
				opts.Host.TLSCA,
				opts.Host.TLSCert,
				opts.Host.TLSKey,
			))
		}
	}

	if opts.HTTPClient != nil {
		sdkOpts = append(sdkOpts, client.WithHTTPClient(opts.HTTPClient))
	}

	cli, err := client.NewClientWithOpts(sdkOpts...)
	if err != nil {
		return nil, fmt.Errorf("create docker client for %q (%s): %w", opts.Host.Name, opts.Host.URL, err)
	}

	endpoint := opts.Host.URL
	if endpoint == "" {
		endpoint = cli.DaemonHost()
	}

	return &sdkClient{
		sdk:      cli,
		endpoint: endpoint,
	}, nil
}

// isRemoteHost reports whether the endpoint requires TLS (tcp:// or https://).
func isRemoteHost(url string) bool {
	url = strings.TrimSpace(url)
	return strings.HasPrefix(url, "tcp://") || strings.HasPrefix(url, "https://")
}

func (c *sdkClient) Ping(ctx context.Context) error {
	if _, err := c.sdk.Ping(ctx); err != nil {
		return fmt.Errorf("ping docker daemon (%s): %w", c.endpoint, err)
	}
	return nil
}

func (c *sdkClient) Endpoint() string {
	return c.endpoint
}

func (c *sdkClient) Close() error {
	return c.sdk.Close()
}
