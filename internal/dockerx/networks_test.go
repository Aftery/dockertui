package dockerx

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const networkListPayload = `[
  {
    "Name": "zzz-overlay",
    "Id": "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff",
    "Created": "2026-11-28T09:00:00Z",
    "Scope": "swarm",
    "Driver": "overlay",
    "Internal": false,
    "Attachable": true,
    "Containers": {"c1": {}, "c2": {}}
  },
  {
    "Name": "bridge",
    "Id": "aaaaaaaaaaaabbbbbbbbbbbbccccccccccccddddddddddddeeeeeeeeeeee0000",
    "Created": "2026-11-28T08:00:00Z",
    "Scope": "local",
    "Driver": "bridge",
    "Internal": true,
    "Attachable": false,
    "Containers": {}
  },
  {
    "Name": "unknown-count",
    "Id": "bbbbbbbbbbbbaaaaaaaaaaaaccccccccccccddddddddddddeeeeeeeeeeee0000",
    "Created": "2026-11-28T07:00:00Z",
    "Scope": "local",
    "Driver": "bridge"
  }
]`

func TestListNetworksWithHTTPTest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.47")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/networks") && r.Method == http.MethodGet:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(networkListPayload))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := newTestClient(t, srv)
	nets, err := cli.ListNetworks(context.Background())
	require.NoError(t, err)
	require.Len(t, nets, 3)

	// Sorted by name ascending: bridge, unknown-count, then zzz-overlay.
	assert.Equal(t, "bridge", nets[0].Name)
	assert.Equal(t, "aaaaaaaaaaaa", nets[0].ShortID)
	assert.Equal(t, "local", nets[0].Scope)
	assert.Equal(t, "bridge", nets[0].Driver)
	assert.True(t, nets[0].Internal)
	assert.False(t, nets[0].Attachable)
	assert.Equal(t, 0, nets[0].Containers)

	assert.Equal(t, "unknown-count", nets[1].Name)
	assert.Equal(t, -1, nets[1].Containers, "omitted list Containers must mean unknown")

	assert.Equal(t, "zzz-overlay", nets[2].Name)
	assert.Equal(t, "ffffffffffff", nets[2].ShortID)
	assert.Equal(t, "swarm", nets[2].Scope)
	assert.Equal(t, "overlay", nets[2].Driver)
	assert.False(t, nets[2].Internal)
	assert.True(t, nets[2].Attachable)
	assert.Equal(t, 2, nets[2].Containers, "container count must come from len(Containers)")
}

func TestNetworkRemoveWithHTTPTest(t *testing.T) {
	var gotMethod, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.47")
			_, _ = w.Write([]byte("OK"))
		case strings.Contains(r.URL.Path, "/networks/"):
			gotMethod, gotPath = r.Method, r.URL.Path
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := newTestClient(t, srv)
	require.NoError(t, cli.NetworkRemove(context.Background(), "net1"))
	assert.Equal(t, http.MethodDelete, gotMethod)
	assert.Contains(t, gotPath, "/networks/net1")
}

func TestNetworkRemoveNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/_ping") {
			w.Header().Set("API-Version", "1.47")
			_, _ = w.Write([]byte("OK"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"network ghost not found"}`))
	}))
	defer srv.Close()

	cli := newTestClient(t, srv)
	err := cli.NetworkRemove(context.Background(), "ghost")
	require.Error(t, err)
	assert.True(t, IsNotFound(err), "404 must map to IsNotFound, got %v", err)
	assert.Contains(t, err.Error(), "remove network ghost")
	assert.Contains(t, err.Error(), srv.URL)
}

func TestNetworkPruneWithHTTPTest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.47")
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/networks/prune"):
			assert.Equal(t, http.MethodPost, r.Method)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"NetworksDeleted":["n1","n2","n3"]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := newTestClient(t, srv)
	report, err := cli.NetworkPrune(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 3, report.ItemsDeleted)
	assert.Equal(t, uint64(0), report.SpaceReclaimed, "network prune reclaims no space")
}

func TestListNetworksErrorWrapped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/_ping") {
			w.Header().Set("API-Version", "1.47")
			_, _ = w.Write([]byte("OK"))
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"message":"boom"}`))
	}))
	defer srv.Close()

	cli := newTestClient(t, srv)
	_, err := cli.ListNetworks(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "list networks")
	assert.Contains(t, err.Error(), srv.URL)
}
