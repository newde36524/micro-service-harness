package memory

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// A pre-existing integration helper opts this package into disposable dependencies.
func livePackage(b testBundle) bool {
	for file, src := range b.files {
		if path.Dir(file) == b.pkg && strings.HasSuffix(file, "_test.go") && bytes.HasPrefix(src, []byte("// harness:integration mysql redis asynq\n")) {
			return true
		}
	}
	return false
}

func docker91(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", args...).Output()
	return strings.TrimSpace(string(out)), err
}

// Never reuse an application DSN, a published non-loopback address or a host volume.
func start91() ([]string, func(), error) {
	return services91(true)
}
func services91(mysql bool) ([]string, func(), error) {
	noop := func() {}
	host := os.Getenv("DOCKER_HOST")
	if host == "" {
		host, _ = docker91("context", "inspect", "--format", "{{.Endpoints.docker.Host}}")
	}
	if !strings.HasPrefix(host, "unix:///") {
		return nil, noop, fmt.Errorf("local docker socket required")
	}
	secret := uuid.NewString()
	var ids []string
	cleanup := func() {
		for _, id := range ids {
			_, _ = docker91("rm", "-fv", id)
		}
	}
	start := func(port int, args ...string) (string, error) {
		p := strconv.Itoa(port)
		name := "harness91-" + uuid.NewString()
		ids = append(ids, name)
		_, err := docker91(append([]string{"run", "-d", "--rm", "--pull=never", "--name", name, "-p", "127.0.0.1::" + p}, args...)...)
		if err != nil {
			return "", fmt.Errorf("container %s unavailable", p)
		}
		addr, err := docker91("port", name, p+"/tcp")
		host, _, e := net.SplitHostPort(addr)
		if err != nil || e != nil || host != "127.0.0.1" {
			return "", fmt.Errorf("unexpected binding %s", p)
		}
		return addr, nil
	}
	var env []string
	if mysql {
		my, err := start(3306, "--tmpfs", "/var/lib/mysql", "-e", "MYSQL_RANDOM_ROOT_PASSWORD=yes", "-e", "MYSQL_DATABASE=harness91", "-e", "MYSQL_USER=probe", "-e", "MYSQL_PASSWORD="+secret, "mysql:8.0")
		if err != nil {
			return nil, cleanup, err
		}
		env = append(env, "HARNESS91_MYSQL=probe:"+secret+"@tcp("+my+")/harness91?timeout=2s&readTimeout=3s&writeTimeout=3s")
	}
	red, err := start(6379, "redis:7.2.1", "redis-server", "--requirepass", secret, "--save", "", "--appendonly", "no")
	if err != nil {
		return nil, cleanup, err
	}
	return append(env, "HARNESS91_REDIS="+red, "HARNESS91_PASSWORD="+secret), cleanup, nil
}

// Persist only the bounded counters from the named test, never service logs.
var liveSummary = rx(`live evidence \{Rows:[0-9]{1,6} Published:[0-9]{1,6} Calls:[0-9]{1,6} Retries:[0-9]{1,6} Trace:(true|false) Early:(true|false) Archived:(true|false)\}`)

func evidence91(data []byte, name string) string {
	scan := bufio.NewScanner(bytes.NewReader(data))
	for scan.Scan() {
		var event struct{ Test, Output, Action string }
		if json.Unmarshal(scan.Bytes(), &event) != nil || event.Action != "output" || !(event.Test == name || strings.HasPrefix(event.Test, name+"/")) {
			continue
		}
		if v := liveSummary.FindString(event.Output); v != "" {
			return v
		}
	}
	return ""
}
