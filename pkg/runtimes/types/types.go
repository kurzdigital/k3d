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
package types

type RuntimeInfo struct {
	Name          string `json:"name,omitempty"`
	Endpoint      string `json:"endpoint,omitempty"`
	Version       string `json:"version,omitempty"`
	OSType        string `json:"ostype,omitempty"`
	OS            string `json:"os,omitempty"`
	Arch          string `json:"arch,omitempty"`
	CgroupVersion string `json:"cgroupversion,omitempty"`
	CgroupDriver  string `json:"cgroupdriver,omitempty"`
	Filesystem    string `json:"filesystem,omitempty"`
	InfoName      string `json:"infoname,omitempty"`
	// HasNvidiaCDI reports whether the runtime has discovered an `nvidia.com/gpu`
	// CDI device. Exposed here so runtime-agnostic callers (e.g. pkg/config) can
	// decide between CDI and the legacy NVIDIA hook without importing a concrete
	// runtime implementation.
	HasNvidiaCDI bool `json:"hasnvidiacdi,omitempty"`
	// HasNvidiaRuntime reports whether the daemon has an "nvidia" runtime
	// registered (NVIDIA Container Toolkit), either as a named runtime or as
	// the daemon default. Used together with HasNvidiaCDI to decide whether
	// NVIDIA GPU passthrough can work at all.
	HasNvidiaRuntime bool `json:"hasnvidiaruntime,omitempty"`
	// NodesKeepID reports that node containers run with userns=keep-id (rootless
	// Podman). Their root then maps to a subordinate UID on the host.
	NodesKeepID bool `json:"nodeskeepid,omitempty"`
	// OCIRuntime is the name of the default low-level runtime, e.g. "runc" or "crun".
	OCIRuntime string `json:"ociruntime,omitempty"`
}

type NodeLogsOpts struct {
	Follow bool
}
