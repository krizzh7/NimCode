//go:build integration

package sandbox

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func dockerImage() string {
	if v := os.Getenv("NIMCODE_DOCKER_IMAGE"); v != "" {
		return v
	}
	return "debian:bookworm-slim"
}

func requireDocker(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "docker", "info").Run(); err != nil {
		t.Skip("docker daemon is not available")
	}
}

// TestDockerIsolationReal exercises an actual container. It only runs with
// `-tags integration` on a machine with Docker.
func TestDockerIsolationReal(t *testing.T) {
	requireDocker(t)
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "hello.txt"), []byte("workspace-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := &Runner{
		Dir: ws, Timeout: 3 * time.Minute, MaxBytes: 256 << 10,
		Docker: DockerOptions{
			Enabled: true, Image: dockerImage(), Shell: "bash",
			Memory: "128m", CPUs: "0.5", Network: false,
		},
	}
	res := r.Run(context.Background(), `set -e
echo "uid=$(id -u)"
cat hello.txt
echo written > written.txt
if [ -e /var/run/docker.sock ]; then echo SOCKET-EXPOSED; exit 1; fi
rootflags=$(awk '$2=="/" {print $4}' /proc/mounts)
case "$rootflags" in *ro*) ;; *) echo "ROOT-NOT-READONLY:$rootflags"; exit 1;; esac
echo checks-ok`)
	if res.Failed() {
		t.Fatalf("container command failed: %+v", res)
	}
	if !strings.Contains(res.Stdout, "uid=65534") {
		t.Fatalf("container did not run unprivileged: %s", res.Stdout)
	}
	if !strings.Contains(res.Stdout, "workspace-data") {
		t.Fatalf("workspace was not mounted: %s", res.Stdout)
	}
	if !strings.Contains(res.Stdout, "checks-ok") {
		t.Fatalf("isolation checks failed: %s%s", res.Stdout, res.Stderr)
	}
	data, err := os.ReadFile(filepath.Join(ws, "written.txt"))
	if err != nil || strings.TrimSpace(string(data)) != "written" {
		t.Fatalf("workspace write did not reach the host: %q %v", data, err)
	}

	// Network must be isolated by default. bash's /dev/tcp is available in the
	// container; a successful connection means isolation failed.
	net := r.Run(context.Background(), `timeout 3 bash -c 'exec 3<>/dev/tcp/1.1.1.1/80' && exit 1 || exit 0`)
	if net.Failed() {
		t.Fatalf("network was reachable despite --network none: %+v", net)
	}

	// Resource limit, best effort across cgroup versions.
	mem := r.Run(context.Background(), `if [ -r /sys/fs/cgroup/memory.max ]; then cat /sys/fs/cgroup/memory.max; elif [ -r /sys/fs/cgroup/memory/memory.limit_in_bytes ]; then cat /sys/fs/cgroup/memory/memory.limit_in_bytes; else echo unknown; fi`)
	limit := strings.TrimSpace(mem.Stdout)
	if limit != "unknown" && limit != "max" {
		if limit != "134217728" {
			t.Fatalf("memory limit not applied: %s", limit)
		}
	}
}
