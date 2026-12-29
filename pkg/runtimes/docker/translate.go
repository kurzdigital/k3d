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
	"maps"
	"net/netip"
	"os"
	"strconv"
	"strings"

	"github.com/docker/docker/api/types"
	docker "github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/go-connections/nat"
	l "github.com/k3d-io/k3d/v5/pkg/logger"
	runtimeErr "github.com/k3d-io/k3d/v5/pkg/runtimes/errors"
	k3d "github.com/k3d-io/k3d/v5/pkg/types"

	dockercliopts "github.com/docker/cli/opts"
	dockerunits "github.com/docker/go-units"
)

// TranslateNodeToContainer translates a k3d node specification to a docker container representation
func TranslateNodeToContainer(node *k3d.Node) (*NodeInDocker, error) {
	init := true
	if disableInit, err := strconv.ParseBool(os.Getenv(k3d.K3dEnvDebugDisableDockerInit)); err == nil && disableInit {
		l.Log().Traceln("docker-init disabled for all containers")
		init = false
	}

	/* initialize everything that we need */
	containerConfig := docker.Config{}
	hostConfig := docker.HostConfig{
		Init:       &init,
		ExtraHosts: node.ExtraHosts,
		// Explicitly require bridge networking. Podman incorrectly uses
		// slirp4netns when running rootless, therefore for rootless podman to
		// work, this must be set.
		NetworkMode: "bridge",
	}
	networkingConfig := network.NetworkingConfig{}

	/* Name & Image */
	containerConfig.Hostname = node.Name
	containerConfig.Image = node.Image

	/* Command & Arguments */
	if node.K3dEntrypoint {
		if node.Role == k3d.AgentRole || node.Role == k3d.ServerRole {
			containerConfig.Entrypoint = []string{
				"/bin/k3d-entrypoint.sh",
			}
		}
	}

	containerConfig.Cmd = []string{}

	containerConfig.Cmd = append(containerConfig.Cmd, node.Cmd...)  // contains k3s command and role-specific required flags/args
	containerConfig.Cmd = append(containerConfig.Cmd, node.Args...) // extra flags/args

	/* Environment Variables */
	containerConfig.Env = node.Env

	/* Labels */
	containerConfig.Labels = withCDIDevicesLabel(node.RuntimeLabels, node.Devices) // has to include the role

	/* Ulimits */
	if len(node.RuntimeUlimits) > 0 {
		hostConfig.Ulimits = node.RuntimeUlimits
	}

	/* Auto-Restart */
	if node.Restart {
		hostConfig.RestartPolicy = docker.RestartPolicy{
			Name: "unless-stopped",
		}
	}

	/* Tmpfs Mounts */
	hostConfig.Tmpfs = make(map[string]string)
	for _, mnt := range k3d.DefaultTmpfsMounts {
		hostConfig.Tmpfs[mnt] = ""
	}

	if node.GPURequest != "" {
		gpuopts := dockercliopts.GpuOpts{}
		if err := gpuopts.Set(node.GPURequest); err != nil {
			return nil, fmt.Errorf("Failed to set GPU Request: %+v", err)
		}
		hostConfig.DeviceRequests = gpuopts.Value()
	}

	// --runtime: select a non-default Docker runtime (e.g. "nvidia" for the
	// classic NVIDIA Container Toolkit, "crun"/"kata" for alternative OCI
	// runtimes). Empty means "use the daemon's default", which is what the
	// docker CLI does when --runtime is not passed.
	if node.DockerRuntime != "" {
		hostConfig.Runtime = node.DockerRuntime
	}

	// --device: each spec is either a host device path ('/dev/nvidia0[:/dev/nvidia0[:rwm]]')
	// or a CDI device ID ('nvidia.com/gpu=all'). Path-style appends to
	// HostConfig.Devices (DeviceMapping); CDI appends to DeviceRequests with
	// Driver="cdi".
	for _, spec := range node.Devices {
		spec = strings.TrimSpace(spec)
		if spec == "" {
			continue
		}
		if mapping, isPath, err := parsePathDeviceMapping(spec); isPath {
			if err != nil {
				return nil, err
			}
			hostConfig.Devices = append(hostConfig.Devices, mapping)
			continue
		}
		// Anything not starting with '/' is treated as a CDI device ID.
		// Validate shape: <vendor>/<class>=<name>.
		if !strings.Contains(spec, "=") || !strings.Contains(spec, "/") {
			return nil, fmt.Errorf("invalid --device spec %q: expected a host path ('/dev/...') or a CDI device ID ('<vendor>/<class>=<name>')", spec)
		}
		hostConfig.DeviceRequests = append(hostConfig.DeviceRequests, docker.DeviceRequest{
			Driver:    "cdi",
			DeviceIDs: []string{spec},
		})
	}

	// memory limits
	// fake meminfo is mounted to hostConfig.Binds
	if node.Memory != "" {
		memory, err := dockerunits.RAMInBytes(node.Memory)
		if err != nil {
			return nil, fmt.Errorf("Failed to set memory limit: %+v", err)
		}
		hostConfig.Memory = memory
	}

	/* They have to run in privileged mode */
	// TODO: can we replace this by a reduced set of capabilities?
	hostConfig.Privileged = true

	applyUserns(nodeUsernsMode(context.Background()), &containerConfig, &hostConfig)

	if node.HostPidMode {
		hostConfig.PidMode = "host"
	}

	/* Volumes */
	hostConfig.Binds = node.Volumes
	// containerConfig.Volumes = map[string]struct{}{} // TODO: do we need this? We only used binds before

	/* Ports */
	exposedPorts := nat.PortSet{}
	for ep := range node.Ports {
		if _, exists := exposedPorts[ep]; !exists {
			exposedPorts[ep] = struct{}{}
		}
	}
	containerConfig.ExposedPorts = exposedPorts
	hostConfig.PortBindings = node.Ports

	/* Network */
	endpointsConfig := map[string]*network.EndpointSettings{}
	for _, net := range node.Networks {
		epSettings := &network.EndpointSettings{}
		endpointsConfig[net] = epSettings
	}

	networkingConfig.EndpointsConfig = endpointsConfig

	/* Static IP */
	if node.IP.IP.IsValid() && node.IP.Static {
		epconf := networkingConfig.EndpointsConfig[node.Networks[0]]
		if epconf.IPAMConfig == nil {
			epconf.IPAMConfig = &network.EndpointIPAMConfig{}
		}
		epconf.IPAMConfig.IPv4Address = node.IP.IP.String()
	}

	if len(node.Networks) > 0 {
		netInfo, err := GetNetwork(context.Background(), node.Networks[0]) // FIXME: only considering first network here, as that's the one k3d creates for a cluster
		if err != nil {
			l.Log().Warnf("Failed to get network information: %v", err)
		} else if netInfo.Driver == "host" {
			hostConfig.NetworkMode = "host"
		}
	}

	return &NodeInDocker{
		ContainerConfig:  containerConfig,
		HostConfig:       hostConfig,
		NetworkingConfig: networkingConfig,
	}, nil
}

// TranslateContainerToNode translates a docker container object into a k3d node representation
func TranslateContainerToNode(cont *types.Container) (*k3d.Node, error) {
	node := &k3d.Node{
		Name:          strings.TrimPrefix(cont.Names[0], "/"), // container name with leading '/' cut off
		Image:         cont.Image,
		RuntimeLabels: cont.Labels,
		Role:          k3d.NodeRoles[cont.Labels[k3d.LabelRole]],
		// TODO: all the rest
	}
	return node, nil
}

// TranslateContainerDetailsToNode translates a docker containerJSON object into a k3d node representation
func TranslateContainerDetailsToNode(containerDetails types.ContainerJSON) (*k3d.Node, error) {
	// first, make sure, that it's actually a k3d managed container by checking if it has all the default labels
	for k, v := range k3d.DefaultRuntimeLabels {
		l.Log().Tracef("TranslateContainerDetailsToNode: Checking for default object label %s=%s on container %s", k, v, containerDetails.Name)
		found := false
		for lk, lv := range containerDetails.Config.Labels {
			if lk == k && lv == v {
				found = true
				break
			}
		}
		if !found {
			l.Log().Debugf("Container %s is missing default label %s=%s in label set %+v", containerDetails.Name, k, v, containerDetails.Config.Labels)
			return nil, runtimeErr.ErrRuntimeContainerUnknown
		}
	}

	// restart -> we only set 'unless-stopped' upon cluster creation
	restart := false
	if containerDetails.HostConfig.RestartPolicy.IsAlways() || containerDetails.HostConfig.RestartPolicy.IsUnlessStopped() {
		restart = true
	}

	// get networks and ensure that the cluster network is first in list
	orderedNetworks := []string{}
	otherNetworks := []string{}
	for networkName := range containerDetails.NetworkSettings.Networks {
		if strings.HasPrefix(networkName, fmt.Sprintf("%s-%s", k3d.DefaultObjectNamePrefix, containerDetails.Config.Labels[k3d.LabelClusterName])) { // FIXME: catch error if label 'k3d.cluster' does not exist, but this should also never be the case
			orderedNetworks = append(orderedNetworks, networkName)
			continue
		}
		otherNetworks = append(otherNetworks, networkName)
	}
	orderedNetworks = append(orderedNetworks, otherNetworks...)

	/**
	 * ServerOpts
	 */

	// IsInit
	serverOpts := k3d.ServerOpts{IsInit: false}
	clusterInitFlagSet := false
	for _, arg := range containerDetails.Args {
		if strings.Contains(arg, "--cluster-init") {
			clusterInitFlagSet = true
			break
		}
	}
	if serverIsInitLabel, ok := containerDetails.Config.Labels[k3d.LabelServerIsInit]; ok {
		if serverIsInitLabel == "true" {
			if !clusterInitFlagSet {
				l.Log().Errorf("Container %s has label %s=true, but the args do not contain the --cluster-init flag", containerDetails.Name, k3d.LabelServerIsInit)
			} else {
				serverOpts.IsInit = true
			}
		}
	}

	// Kube API
	serverOpts.KubeAPI = &k3d.ExposureOpts{}
	for k, v := range containerDetails.Config.Labels {
		if k == k3d.LabelServerAPIHostIP {
			serverOpts.KubeAPI.Binding.HostIP = v
		} else if k == k3d.LabelServerAPIHost {
			serverOpts.KubeAPI.Host = v
		} else if k == k3d.LabelServerAPIPort {
			serverOpts.KubeAPI.Binding.HostPort = v
		}
	}

	// labels: only copy k3d.* labels
	labels := map[string]string{}
	for k, v := range containerDetails.Config.Labels {
		if strings.HasPrefix(k, "k3d") {
			labels[k] = v
		}
	}

	// status
	nodeState := k3d.NodeState{
		Running: containerDetails.ContainerJSONBase.State.Running,
		Status:  containerDetails.ContainerJSONBase.State.Status,
	}

	// memory limit
	memoryStr := dockerunits.HumanSize(float64(containerDetails.HostConfig.Memory))
	// no-limit is returned as 0B, filter this out
	if memoryStr == "0B" {
		memoryStr = ""
	}

	// IP
	var nodeIP k3d.NodeIP
	var clusterNet *network.EndpointSettings
	if netLabel, ok := labels[k3d.LabelNetwork]; ok {
		for netName, net := range containerDetails.NetworkSettings.Networks {
			if netName == netLabel {
				clusterNet = net
			}
		}
	} else {
		l.Log().Debugf("no netlabel present on container %s", containerDetails.Name)
	}
	if clusterNet != nil && labels[k3d.LabelNetwork] != "host" {
		parsedIP, err := netip.ParseAddr(clusterNet.IPAddress)
		if err != nil {
			if nodeState.Running && nodeState.Status != "restarting" { // if the container is not running or currently restarting, it won't have an IP, so we don't error in that case
				return nil, fmt.Errorf("failed to parse IP '%s' for container '%s': %s\nStatus: %v\n%+v", clusterNet.IPAddress, containerDetails.Name, err, nodeState.Status, containerDetails.NetworkSettings)
			} else {
				l.Log().Tracef("failed to parse IP '%s' for container '%s', likely because it's not running (or restarting): %v", clusterNet.IPAddress, containerDetails.Name, err)
			}
		}
		isStaticIP := false
		if staticIPLabel, ok := labels[k3d.LabelNodeStaticIP]; ok && staticIPLabel != "" {
			isStaticIP = true
		}
		if parsedIP.IsValid() {
			nodeIP = k3d.NodeIP{
				IP:     parsedIP,
				Static: isStaticIP,
			}
		}
	} else {
		l.Log().Debugf("failed to get IP for container %s as we couldn't find the cluster network", containerDetails.Name)
	}

	// K3dEntrypoint: nodes created with any K3D_FIX_* enabled run through the
	// umbrella entrypoint. Reconstruct that from the container's actual
	// entrypoint so callers can tell without relying on this process' env.
	k3dEntrypoint := false
	for _, ep := range containerDetails.Config.Entrypoint {
		if ep == "/bin/k3d-entrypoint.sh" {
			k3dEntrypoint = true
			break
		}
	}

	// HostConfig.Binds only includes explicit binds; anonymous volumes (auto-
	// created by Docker for image VOLUME directives, e.g. /var/lib/rancher/k3s
	// on the k3s image) live in containerDetails.Mounts. We surface them as
	// pseudo-binds in the form "<volume-name>:<dest>[:<mode>]" so that callers
	// that recreate a node from its reconstructed spec (NodeReplace via
	// `node edit` and friends) keep the same persistent state — losing them
	// silently wipes whatever the image declared as persistent (e.g. etcd data).
	// Mounts also re-lists every Bind, so dedupe by destination.
	volumes := append([]string{}, containerDetails.HostConfig.Binds...)
	bindDests := make(map[string]struct{}, len(volumes))
	for _, b := range containerDetails.HostConfig.Binds {
		parts := strings.SplitN(b, ":", 3)
		if len(parts) >= 2 {
			bindDests[parts[1]] = struct{}{}
		}
	}
	for _, m := range containerDetails.Mounts {
		if m.Type != "volume" || m.Name == "" {
			continue
		}
		if _, dup := bindDests[m.Destination]; dup {
			continue
		}
		entry := fmt.Sprintf("%s:%s", m.Name, m.Destination)
		if m.Mode != "" {
			entry = fmt.Sprintf("%s:%s", entry, m.Mode)
		}
		volumes = append(volumes, entry)
		bindDests[m.Destination] = struct{}{}
	}

	// Re-derive --device specs from the container's runtime config so a
	// later NodeReplace recreates the same device mappings. Path-style
	// devices come from HostConfig.Devices; CDI-driver requests come from
	// HostConfig.DeviceRequests with Driver=="cdi". The legacy `--gpus`
	// path (Driver==""/"nvidia" etc.) is intentionally NOT round-tripped
	// here — that field is owned by node.GPURequest, not by node.Devices.
	var devices []string
	for _, d := range containerDetails.HostConfig.Devices {
		spec := d.PathOnHost
		if d.PathInContainer != "" && d.PathInContainer != d.PathOnHost {
			spec = fmt.Sprintf("%s:%s", spec, d.PathInContainer)
		}
		if d.CgroupPermissions != "" && d.CgroupPermissions != "rwm" {
			if !strings.Contains(spec, ":") {
				spec = fmt.Sprintf("%s:%s", spec, d.PathOnHost)
			}
			spec = fmt.Sprintf("%s:%s", spec, d.CgroupPermissions)
		}
		devices = append(devices, spec)
	}
	var cdiDevices []string
	for _, dr := range containerDetails.HostConfig.DeviceRequests {
		if dr.Driver == "cdi" {
			cdiDevices = append(cdiDevices, dr.DeviceIDs...)
		}
	}
	// Podman does not report the requests, then only the label tells.
	if label := labels[k3d.LabelNodeCDIDevices]; len(cdiDevices) == 0 && label != "" {
		cdiDevices = strings.Split(label, ",")
	}
	devices = append(devices, cdiDevices...)

	// Prefer the image *reference* the container was created with over the
	// resolved image ID (ContainerJSONBase.Image is a sha256 digest): specs
	// reconstructed for comparison or node recreation should carry the same
	// form of reference the user (and the create path) uses.
	imageRef := containerDetails.Config.Image
	if imageRef == "" {
		imageRef = containerDetails.Image
	}

	node := &k3d.Node{
		Name:          strings.TrimPrefix(containerDetails.Name, "/"), // container name with leading '/' cut off
		Role:          k3d.NodeRoles[containerDetails.Config.Labels[k3d.LabelRole]],
		Image:         imageRef,
		K3dEntrypoint: k3dEntrypoint,
		Volumes:       volumes,
		Env:           containerDetails.Config.Env,
		Cmd:           containerDetails.Config.Cmd,
		Args:          []string{}, // empty, since Cmd already contains flags
		Ports:         containerDetails.HostConfig.PortBindings,
		Restart:       restart,
		Created:       containerDetails.Created,
		RuntimeLabels: labels,
		Networks:      orderedNetworks,
		ServerOpts:    serverOpts,
		AgentOpts:     k3d.AgentOpts{},
		State:         nodeState,
		Memory:        memoryStr,
		IP:            nodeIP, // only valid for the cluster network
		Devices:       devices,
		DockerRuntime: labels[k3d.LabelNodeDockerRuntime], // NOT HostConfig.Runtime: that reflects the daemon's *resolved* runtime, which would pin the daemon default on recreation (and misreport "nvidia" on default-runtime=nvidia hosts)
	}
	return node, nil
}

// withCDIDevicesLabel returns the labels plus one that names the CDI devices a node
// requests, so that a replacement of the node can request them again.
func withCDIDevicesLabel(labels map[string]string, devices []string) map[string]string {
	cdi := []string{}
	for _, spec := range devices {
		if spec = strings.TrimSpace(spec); spec != "" && !strings.HasPrefix(spec, "/") {
			cdi = append(cdi, spec)
		}
	}
	if _, labelled := labels[k3d.LabelNodeCDIDevices]; len(cdi) == 0 && !labelled {
		return labels
	}
	result := maps.Clone(labels)
	if result == nil {
		result = map[string]string{}
	}
	delete(result, k3d.LabelNodeCDIDevices)
	if len(cdi) > 0 {
		result[k3d.LabelNodeCDIDevices] = strings.Join(cdi, ",")
	}
	return result
}

// parsePathDeviceMapping parses a Docker-style path device spec into a
// DeviceMapping. Returns (mapping, true, nil) if the spec looks like a
// host path; (zero, false, nil) otherwise (caller should try CDI). A
// path-style spec with malformed cgroup permissions yields
// (zero, true, err).
//
// Accepted forms:
//
//	/dev/X                    → host = container = /dev/X, perms "rwm"
//	/dev/X:/dev/Y             → host /dev/X, container /dev/Y, perms "rwm"
//	/dev/X:/dev/Y:r           → full triple
//
// We treat anything starting with "/" as a path; CDI device IDs always
// have the shape "<vendor>/<class>=<name>" which never starts with "/".
func parsePathDeviceMapping(spec string) (docker.DeviceMapping, bool, error) {
	if !strings.HasPrefix(spec, "/") {
		return docker.DeviceMapping{}, false, nil
	}
	parts := strings.SplitN(spec, ":", 3)
	mapping := docker.DeviceMapping{
		PathOnHost:        parts[0],
		PathInContainer:   parts[0],
		CgroupPermissions: "rwm",
	}
	if len(parts) >= 2 && parts[1] != "" {
		mapping.PathInContainer = parts[1]
	}
	if len(parts) == 3 && parts[2] != "" {
		// Validate the permission triple like the docker CLI does: any
		// non-empty, non-repeating combination of 'r', 'w' and 'm'.
		// Catching this client-side gives a clear error instead of an
		// opaque daemon-side failure at container creation time.
		seen := make(map[rune]bool, 3)
		for _, c := range parts[2] {
			if (c != 'r' && c != 'w' && c != 'm') || seen[c] {
				return docker.DeviceMapping{}, true, fmt.Errorf("invalid cgroup permissions %q in device spec %q: must be a combination of 'r', 'w' and 'm'", parts[2], spec)
			}
			seen[c] = true
		}
		mapping.CgroupPermissions = parts[2]
	}
	return mapping, true, nil
}
