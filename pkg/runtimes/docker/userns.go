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
	"net/http"
	"os"
	"strings"

	"github.com/docker/docker/api/types"
	docker "github.com/docker/docker/api/types/container"
	dockerclient "github.com/docker/docker/client"
	l "github.com/k3d-io/k3d/v5/pkg/logger"
	k3d "github.com/k3d-io/k3d/v5/pkg/types"
)

const (
	usernsHost   docker.UsernsMode = "host"
	usernsKeepID docker.UsernsMode = "keep-id"
)

// nodeUsernsMode picks the user namespace for node containers.
//
// Rootless Podman maps only the container's root to the calling user, so a pod
// running with that user's UID could not write to host paths mounted into the
// nodes. "keep-id" maps the UID to itself instead. Everything else gets "host",
// which privileged containers need when Docker runs with userns-remap.
// K3D_NODE_USERNS overrides the choice.
func nodeUsernsMode(ctx context.Context) docker.UsernsMode {
	if mode := os.Getenv(k3d.K3dEnvNodeUserns); mode != "" {
		return docker.UsernsMode(mode)
	}
	mode, err := detectUsernsMode(ctx)
	if err != nil {
		l.Log().Warnf("could not detect whether the runtime is rootless Podman, assuming it is not: %v", err)
		return usernsHost
	}
	return mode
}

func detectUsernsMode(ctx context.Context) (docker.UsernsMode, error) {
	info, err := systemInfo(ctx)
	if err != nil {
		return "", err
	}
	if !isRootless(info.SecurityOptions) {
		return usernsHost, nil
	}

	client, err := GetDockerClient()
	if err != nil {
		return "", err
	}
	defer client.Close()
	podman, err := isPodman(ctx, client)
	if err != nil {
		return "", err
	}
	if podman {
		return usernsKeepID, nil
	}
	return usernsHost, nil
}

// isPodman tells Podman from Docker. Podman sends its own header with every
// response; its version endpoint would work too, but is as slow as info.
func isPodman(ctx context.Context, client dockerclient.APIClient) (bool, error) {
	if !strings.HasPrefix(client.DaemonHost(), "unix://") {
		version, err := client.ServerVersion(ctx)
		if err != nil {
			return false, err
		}
		return hasPodmanComponent(version), nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost/_ping", nil)
	if err != nil {
		return false, err
	}
	resp, err := client.HTTPClient().Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	return resp.Header.Get("Libpod-API-Version") != "", nil
}

func hasPodmanComponent(version types.Version) bool {
	for _, c := range version.Components {
		if strings.HasPrefix(c.Name, "Podman") {
			return true
		}
	}
	return false
}

func isRootless(securityOptions []string) bool {
	for _, o := range securityOptions {
		if o == "name=rootless" || strings.HasPrefix(o, "name=rootless,") {
			return true
		}
	}
	return false
}

// applyUserns sets the user namespace mode. With keep-id, Podman would also run
// the container as the calling user unless told otherwise, and k3s needs root.
func applyUserns(mode docker.UsernsMode, config *docker.Config, hostConfig *docker.HostConfig) {
	hostConfig.UsernsMode = mode
	if strings.HasPrefix(string(mode), string(usernsKeepID)) {
		config.User = "0:0"
	}
}
