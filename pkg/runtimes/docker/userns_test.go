/*
Copyright © 2020-2023 The k3d Author(s)

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in
all copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN
THE SOFTWARE.
*/

package docker

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path"
	"path/filepath"
	"testing"

	"github.com/docker/docker/api/types"
	docker "github.com/docker/docker/api/types/container"
	k3d "github.com/k3d-io/k3d/v5/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeRuntime serves the endpoints the detection uses and counts the requests.
func fakeRuntime(t *testing.T, securityOptions string, podman bool) map[string]int {
	socket := filepath.Join(t.TempDir(), "runtime.sock")
	listener, err := net.Listen("unix", socket)
	require.NoError(t, err)

	requests := map[string]int{}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests[path.Base(r.URL.Path)]++
		if podman {
			w.Header().Set("Libpod-API-Version", "6.2.1")
		}
		w.Header().Set("Content-Type", "application/json")
		if path.Base(r.URL.Path) == "info" {
			fmt.Fprintf(w, `{"SecurityOptions": [%s]}`, securityOptions)
		}
	}))
	server.Listener.Close()
	server.Listener = listener
	server.Start()

	t.Setenv("DOCKER_HOST", "unix://"+socket)
	cachedSystemInfo.info = nil
	t.Cleanup(func() {
		server.Close()
		cachedSystemInfo.info = nil
	})
	return requests
}

func TestNodeUsernsModeDetection(t *testing.T) {
	tests := map[string]struct {
		securityOptions string
		podman          bool
		want            docker.UsernsMode
	}{
		"rootless Podman": {`"name=seccomp,profile=default", "name=rootless"`, true, usernsKeepID},
		"rootful Podman":  {`"name=seccomp,profile=default"`, true, usernsHost},
		"rootless Docker": {`"name=rootless", "name=cgroupns"`, false, usernsHost},
		"rootful Docker":  {`"name=cgroupns"`, false, usernsHost},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			requests := fakeRuntime(t, tt.securityOptions, tt.podman)
			assert.Equal(t, tt.want, nodeUsernsMode(context.Background()))
			assert.Equal(t, tt.want, nodeUsernsMode(context.Background()))
			assert.Equal(t, 1, requests["info"], "info is slow on Podman, ask once")
			assert.Zero(t, requests["version"], "version is slow on Podman")
		})
	}
}

func TestHasPodmanComponent(t *testing.T) {
	assert.True(t, hasPodmanComponent(types.Version{Components: []types.ComponentVersion{{Name: "Podman Engine"}, {Name: "Conmon"}}}))
	assert.False(t, hasPodmanComponent(types.Version{Components: []types.ComponentVersion{{Name: "Engine"}, {Name: "containerd"}}}))
}

func TestNodeUsernsModeOverride(t *testing.T) {
	t.Setenv(k3d.K3dEnvNodeUserns, "keep-id:uid=1000")
	assert.Equal(t, docker.UsernsMode("keep-id:uid=1000"), nodeUsernsMode(context.Background()))
}

func TestApplyUserns(t *testing.T) {
	config, hostConfig := docker.Config{}, docker.HostConfig{}
	applyUserns(usernsHost, &config, &hostConfig)
	assert.Equal(t, usernsHost, hostConfig.UsernsMode)
	assert.Empty(t, config.User)

	applyUserns(usernsKeepID, &config, &hostConfig)
	assert.Equal(t, usernsKeepID, hostConfig.UsernsMode)
	assert.Equal(t, "0:0", config.User)
}
