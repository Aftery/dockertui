package dockerx_test

import (
	"context"
	"io"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/aftery/dockertui/internal/dockerx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestIntegrationExec exercises the exec path against a real daemon.
//
// It deliberately does NOT create containers: dockertui's Client has no
// ContainerCreate, and an integration test should not need an unreviewed API to
// exist. Instead it execs read-only commands inside a container that is already
// running, and skips when there is none (the common case on a fresh host).
//
//	DOCKER_INTEGRATION=1 go test -race -run TestIntegrationExec ./internal/dockerx/
func TestIntegrationExec(t *testing.T) {
	cli := requireDaemon(t)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	containers, err := cli.ListContainers(ctx, false)
	require.NoError(t, err)

	var target dockerx.ContainerSummary
	found := false
	for _, c := range containers {
		if c.State != "running" {
			continue
		}
		target, found = c, true
		break
	}
	if !found {
		t.Skip("no running container available; start one to exercise exec integration")
	}
	t.Logf("exec target: %s (%s) image=%s", target.Name, target.ShortID, target.Image)

	t.Run("one-shot command", func(t *testing.T) {
		c, c2 := context.WithTimeout(context.Background(), 30*time.Second)
		defer c2()
		res, err := cli.ExecCommand(c, target.ID, dockerx.ExecOptions{Cmd: []string{"sh", "-c", "echo out; echo err >&2; exit 3"}})
		if err != nil {
			t.Skipf("container has no /bin/sh (distroless?): %v", err)
		}
		assert.Equal(t, 3, res.ExitCode)
		assert.Contains(t, res.Stdout, "out")
		assert.Contains(t, res.Stderr, "err")
		assert.NotContains(t, res.Stdout, "\x01\x00\x00\x00", "frame headers must be stripped")
	})

	t.Run("detect shell", func(t *testing.T) {
		c, c2 := context.WithTimeout(context.Background(), 30*time.Second)
		defer c2()
		shell, err := dockerx.DetectShell(c, cli, target.ID, "")
		if err != nil {
			t.Skipf("no shell in the target container: %v", err)
		}
		assert.NotEmpty(t, shell)
		t.Logf("detected shell: %s", shell)
	})

	t.Run("tty session and resize", func(t *testing.T) {
		c, c2 := context.WithTimeout(context.Background(), 60*time.Second)
		defer c2()

		session, stream, err := cli.Exec(c, target.ID, dockerx.ExecOptions{
			Cmd:  []string{"sh"},
			TTY:  true,
			Rows: 24,
			Cols: 80,
		})
		if err != nil {
			t.Skipf("cannot open a tty session (distroless or tty-less image): %v", err)
		}
		defer func() { _ = session.Close() }()

		// Resize first, then ask the shell to report its own geometry: this is
		// the plan's "stty size must match the new size" acceptance check.
		require.NoError(t, session.Resize(30, 100))
		time.Sleep(200 * time.Millisecond)

		// The container tty echoes input, so the command text itself comes back
		// verbatim. Waiting for a marker *word* would therefore match the echo
		// and return before the command ever ran. Wait instead for a line that
		// looks like "<rows> <cols>" — that can only be stty's own output.
		if _, err := io.WriteString(stream, "stty size\n"); err != nil {
			t.Fatalf("write to session: %v", err)
		}

		geometry := regexp.MustCompile(`(?m)^(\d+) (\d+)\s*$`)
		out := make(chan string, 1)
		go func() {
			buf := make([]byte, 4096)
			var sb strings.Builder
			for {
				n, rerr := stream.Read(buf)
				if n > 0 {
					sb.Write(buf[:n])
					if geometry.MatchString(sb.String()) {
						time.Sleep(100 * time.Millisecond)
						break
					}
				}
				if rerr != nil {
					break
				}
			}
			out <- sb.String()
		}()

		select {
		case got := <-out:
			t.Logf("session output: %q", got)
			m := geometry.FindStringSubmatch(got)
			require.Len(t, m, 3, "stty size never reported a geometry; output=%q", got)
			assert.Equal(t, "30", m[1], "rows must match the resized geometry")
			assert.Equal(t, "100", m[2], "cols must match the resized geometry")
		case <-time.After(30 * time.Second):
			t.Fatal("timed out waiting for the interactive session output")
		}

		// Close ends the session; a shell killed by the closed connection may
		// report any code, so only the absence of an error is asserted here.
		require.NoError(t, session.Close())
	})
}
