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
	"testing"

	"github.com/docker/docker/api/types"
	docker "github.com/docker/docker/api/types/container"
	k3d "github.com/k3d-io/k3d/v5/pkg/types"
	"github.com/stretchr/testify/assert"
)

func TestUsernsModeFor(t *testing.T) {
	podman := types.Version{Components: []types.ComponentVersion{{Name: "Podman Engine"}, {Name: "Conmon"}}}
	engine := types.Version{Components: []types.ComponentVersion{{Name: "Engine"}, {Name: "containerd"}}}

	assert.Equal(t, usernsKeepID, usernsModeFor(podman, []string{"name=seccomp,profile=default", "name=rootless"}))
	assert.Equal(t, usernsHost, usernsModeFor(podman, []string{"name=seccomp,profile=default"}))
	assert.Equal(t, usernsHost, usernsModeFor(engine, []string{"name=rootless", "name=cgroupns"}))
	assert.Equal(t, usernsHost, usernsModeFor(engine, nil))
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
