package client

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/k3d-io/k3d/v5/pkg/runtimes"
	runtimeTypes "github.com/k3d-io/k3d/v5/pkg/runtimes/types"
	k3d "github.com/k3d-io/k3d/v5/pkg/types"
	"github.com/stretchr/testify/require"
)

const registered = `"Successfully registered node" node="test"`

type nodeState struct {
	running bool
	status  string
}

var (
	nodeRunning = nodeState{true, "running"}
	// A container between two starts: Docker and Podman report it differently.
	restartingDocker = nodeState{true, "restarting"}
	restartingPodman = nodeState{false, "exited"}
)

// restartingRuntime is a node that ends and comes back. Every log stream is one run of it.
type restartingRuntime struct {
	runtimes.Runtime
	sync.Mutex           // the status is also read in the background
	between    nodeState // state after each run
	gone       bool      // it does not come back
	runs       []string  // log of each run
	logs       int       // log streams opened
	polls      int       // status requests since the last run ended
	execs      []error   // result of each exec
	writes     int
}

func (r *restartingRuntime) state() nodeState {
	if r.logs == 0 && r.writes == 0 || !r.gone && r.polls > 2 {
		return nodeRunning
	}
	return r.between
}

func (r *restartingRuntime) GetNodeStatus(context.Context, *k3d.Node) (bool, string, error) {
	r.Lock()
	defer r.Unlock()
	r.polls++
	s := r.state()
	return s.running, s.status, nil
}

func (r *restartingRuntime) GetNodeLogs(context.Context, *k3d.Node, time.Time, *runtimeTypes.NodeLogsOpts) (io.ReadCloser, error) {
	r.Lock()
	defer r.Unlock()
	if s := r.state(); s != nodeRunning {
		return nil, errors.New("not running")
	}
	log := r.runs[min(r.logs, len(r.runs)-1)]
	r.logs++
	r.polls = 0
	return io.NopCloser(strings.NewReader(log)), nil
}

func (r *restartingRuntime) ReadFromNode(context.Context, string, *k3d.Node) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader(strings.Repeat("\x00", 512) + "127.0.0.1 localhost\n")), nil
}

func (r *restartingRuntime) WriteToNode(context.Context, []byte, string, os.FileMode, *k3d.Node) error {
	r.Lock()
	defer r.Unlock()
	r.writes++
	r.polls = 0
	return nil
}

func (r *restartingRuntime) ExecInNode(context.Context, *k3d.Node, []string) error {
	return r.execs[min(r.writes, len(r.execs))-1]
}

func shortGracePeriod(t *testing.T) {
	old := nodeExitedGracePeriod
	nodeExitedGracePeriod = 1500 * time.Millisecond
	t.Cleanup(func() { nodeExitedGracePeriod = old })
}

func TestNodeWaitForLogMessageAfterRestart(t *testing.T) {
	for name, between := range map[string]nodeState{"docker": restartingDocker, "podman": restartingPodman} {
		for what, firstRun := range map[string]string{
			"no output":        "",
			"error, not fatal": "level=error msg=\"Shutdown request received\"\nk3d cleanup finished! Bye!\n",
			"fatal":            "level=fatal msg=\"no\"\n",
		} {
			t.Run(name+"/"+what, func(t *testing.T) {
				t.Parallel()
				r := &restartingRuntime{between: between, runs: []string{firstRun, registered + "\n"}}
				require.NoError(t, NodeWaitForLogMessage(context.Background(), r, &k3d.Node{Name: "test"}, registered, time.Now()))
				require.Equal(t, 2, r.logs)
			})
		}
	}
}

func TestNodeWaitForLogMessageGivesUp(t *testing.T) {
	shortGracePeriod(t)
	t.Run("node does not come back", func(t *testing.T) {
		r := &restartingRuntime{between: restartingPodman, gone: true, runs: []string{"last words\n"}}
		err := NodeWaitForLogMessage(context.Background(), r, &k3d.Node{Name: "test"}, registered, time.Now())
		require.ErrorContains(t, err, "status=exited")
		require.ErrorContains(t, err, "last words")
		require.Equal(t, 1, r.logs)
	})
	t.Run("node keeps restarting", func(t *testing.T) {
		r := &restartingRuntime{between: restartingDocker, runs: []string{"flag provided but not defined\n"}}
		err := NodeWaitForLogMessage(context.Background(), r, &k3d.Node{Name: "test"}, registered, time.Now())
		require.ErrorContains(t, err, "flag provided but not defined")
		require.Equal(t, k3d.DefaultNodeWaitForLogMessageRestartLimit, r.logs)
	})
	t.Run("timeout", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		r := &restartingRuntime{between: restartingDocker, gone: true, runs: []string{""}}
		err := NodeWaitForLogMessage(ctx, r, &k3d.Node{Name: "test"}, registered, time.Now())
		require.ErrorIs(t, err, context.DeadlineExceeded)
	})
}

func TestInjectHostAliasesAfterRestart(t *testing.T) {
	shortGracePeriod(t)
	procReady := errors.New("procReady not received")
	aliases := []k3d.HostAlias{{IP: "10.0.0.1", Hostnames: []string{"host.k3d.internal"}}}
	node := &k3d.Node{Name: "test"}

	for name, between := range map[string]nodeState{"docker": restartingDocker, "podman": restartingPodman} {
		t.Run(name, func(t *testing.T) {
			r := &restartingRuntime{between: between, execs: []error{procReady, nil}}
			require.NoError(t, injectHostAliases(context.Background(), r, node, aliases))
			require.Equal(t, 2, r.writes, "the whole file has to be written again")
		})
	}
	t.Run("node does not come back", func(t *testing.T) {
		r := &restartingRuntime{between: restartingPodman, gone: true, execs: []error{procReady}}
		require.ErrorIs(t, injectHostAliases(context.Background(), r, node, aliases), procReady)
		require.Equal(t, 1, r.writes)
	})
	t.Run("node is fine, writing is not", func(t *testing.T) {
		r := &restartingRuntime{between: nodeRunning, execs: []error{procReady}}
		require.ErrorIs(t, injectHostAliases(context.Background(), r, node, aliases), procReady)
		require.Equal(t, hostAliasesAttempts, r.writes)
	})
}
