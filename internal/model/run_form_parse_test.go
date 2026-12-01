package model

import (
	"strings"
	"testing"

	"github.com/aftery/dockertui/internal/dockerx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParsePorts(t *testing.T) {
	cases := []struct {
		name   string
		raw    string
		want   []dockerx.PortMapping
		errSub string
	}{
		{"empty", "", nil, ""},
		{"container only", "8080", []dockerx.PortMapping{{ContainerPort: "8080", Protocol: "tcp"}}, ""},
		{"host and container", "8080:80", []dockerx.PortMapping{{HostPort: "8080", ContainerPort: "80", Protocol: "tcp"}}, ""},
		{"random host", ":80", []dockerx.PortMapping{{ContainerPort: "80", Protocol: "tcp"}}, ""},
		{"udp", "53:53/udp", []dockerx.PortMapping{{HostPort: "53", ContainerPort: "53", Protocol: "udp"}}, ""},
		{"sctp", "3868:3868/sctp", []dockerx.PortMapping{{HostPort: "3868", ContainerPort: "3868", Protocol: "sctp"}}, ""},
		{
			"list with spaces",
			"8080:80, 443:443",
			[]dockerx.PortMapping{
				{HostPort: "8080", ContainerPort: "80", Protocol: "tcp"},
				{HostPort: "443", ContainerPort: "443", Protocol: "tcp"},
			},
			"",
		},
		{"non numeric", "abc", nil, "端口:"},
		{"out of range", "70000:80", nil, "端口:"},
		{"zero port", "0:80", nil, "端口:"},
		{"bad protocol", "80/icmp", nil, "端口:"},
		{"too many parts", "1:2:3", nil, "端口:"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parsePorts(tc.raw)
			if tc.errSub != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.errSub)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestParseMounts(t *testing.T) {
	cases := []struct {
		name   string
		raw    string
		want   []dockerx.MountSpec
		errSub string
	}{
		{"empty", "", nil, ""},
		{"bind ro", "/data:/data:ro", []dockerx.MountSpec{{Source: "/data", Target: "/data", ReadOnly: true}}, ""},
		{"bind rw", "/a:/b:rw", []dockerx.MountSpec{{Source: "/a", Target: "/b"}}, ""},
		{"named volume", "appvol:/var/lib/app", []dockerx.MountSpec{{Source: "appvol", Target: "/var/lib/app"}}, ""},
		{"windows source", `C:\data:/data`, []dockerx.MountSpec{{Source: `C:\data`, Target: "/data"}}, ""},
		{
			"list",
			"/data:/data:ro, vol:/lib",
			[]dockerx.MountSpec{
				{Source: "/data", Target: "/data", ReadOnly: true},
				{Source: "vol", Target: "/lib"},
			},
			"",
		},
		{"missing target", "/data:", nil, "挂载:"},
		{"missing source", ":/data", nil, "挂载:"},
		{"no colon", "/data", nil, "挂载:"},
		{"relative target", "/data:data", nil, "挂载:"},
		{"windows target unsupported", `C:\data:C:\app`, nil, "挂载:"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseMounts(tc.raw)
			if tc.errSub != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.errSub)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestParseEnv(t *testing.T) {
	cases := []struct {
		name   string
		raw    string
		want   []string
		errSub string
	}{
		{"empty", "", nil, ""},
		{"single", "A=1", []string{"A=1"}, ""},
		{"empty value", "EMPTY=", []string{"EMPTY="}, ""},
		{"list with blanks", "A=1, , B=2", []string{"A=1", "B=2"}, ""},
		{"no equals", "NOEQUALS", nil, "环境变量:"},
		{"empty key", "=v", nil, "环境变量:"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseEnv(tc.raw)
			if tc.errSub != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.errSub)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestParseRestart(t *testing.T) {
	cases := []struct {
		name   string
		raw    string
		want   string
		errSub string
	}{
		{"empty means no", "", "no", ""},
		{"blank means no", "   ", "no", ""},
		{"no", "no", "no", ""},
		{"always", "always", "always", ""},
		{"unless-stopped", "unless-stopped", "unless-stopped", ""},
		{"on-failure", "on-failure", "on-failure", ""},
		{"on-failure with retries", "on-failure:3", "on-failure:3", ""},
		{"case normalized", "On-Failure:2", "on-failure:2", ""},
		{"unknown", "foo", "", "restart:"},
		{"negative retries", "on-failure:-1", "", "restart:"},
		{"non numeric retries", "on-failure:x", "", "restart:"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseRestart(tc.raw)
			if tc.errSub != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.errSub)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestParseEntrypoint(t *testing.T) {
	assert.Nil(t, parseEntrypoint(""))
	assert.Nil(t, parseEntrypoint("   "))
	assert.Equal(t, []string{"/bin/sh"}, parseEntrypoint("/bin/sh"))
	assert.Equal(t, []string{"/bin/sh", "-c"}, parseEntrypoint("  /bin/sh   -c  "))
}

func TestParseLongListsAreNotTruncated(t *testing.T) {
	raw := strings.Repeat("A=1,", 100)
	got, err := parseEnv(raw)
	require.NoError(t, err)
	assert.Len(t, got, 100, "长环境变量串必须完整解析")
}
