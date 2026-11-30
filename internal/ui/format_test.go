package ui

import (
	"math"
	"testing"
	"time"

	"github.com/aftery/dockertui/internal/dockerx"
	"github.com/stretchr/testify/assert"
)

func TestFormatPorts(t *testing.T) {
	assert.Equal(t, "-", FormatPorts(nil))

	ports := []dockerx.PortBinding{
		{IP: "0.0.0.0", PublicPort: 8080, PrivatePort: 80, Type: "tcp"},
		{IP: "::", PublicPort: 8080, PrivatePort: 80, Type: "tcp"},
		{IP: "127.0.0.1", PublicPort: 9090, PrivatePort: 9000, Type: "tcp"},
		{PrivatePort: 443, Type: "tcp"},
	}
	assert.Equal(t, "8080->80/tcp, 127.0.0.1:9090->9000/tcp, 443/tcp", FormatPorts(ports))
}

func TestFormatDuration(t *testing.T) {
	assert.Equal(t, "0s", FormatDuration(-5*time.Second))
	assert.Equal(t, "42s", FormatDuration(42*time.Second))
	assert.Equal(t, "15m", FormatDuration(15*time.Minute))
	assert.Equal(t, "3h", FormatDuration(3*time.Hour+10*time.Minute))
	assert.Equal(t, "4d", FormatDuration(4*24*time.Hour))
}

func TestTruncate(t *testing.T) {
	assert.Equal(t, "hello", Truncate("hello", 10))
	assert.Equal(t, "he...", Truncate("hello world", 5))
	assert.Equal(t, "hel", Truncate("hello", 3))
	assert.Equal(t, "", Truncate("hello", 0))
}

func TestFormatBytes(t *testing.T) {
	assert.Equal(t, "0 B", FormatBytes(0))
	assert.Equal(t, "512 B", FormatBytes(512))
	assert.Equal(t, "1.0 KiB", FormatBytes(1024))
	assert.Equal(t, "1.5 KiB", FormatBytes(1536))
	assert.Equal(t, "2.5 MiB", FormatBytes(2*1024*1024+512*1024))
	assert.Equal(t, "3.0 GiB", FormatBytes(3*1024*1024*1024))
	assert.Equal(t, "1.0 TiB", FormatBytes(1024*1024*1024*1024))
}

func TestFormatPercent(t *testing.T) {
	assert.Equal(t, "0.0%", FormatPercent(0))
	assert.Equal(t, "0.0%", FormatPercent(-3.2))
	assert.Equal(t, "0.0%", FormatPercent(math.NaN()))
	assert.Equal(t, "0.0%", FormatPercent(math.Inf(1)))
	assert.Equal(t, "12.5%", FormatPercent(12.5))
	assert.Equal(t, "150.3%", FormatPercent(150.34))
}
