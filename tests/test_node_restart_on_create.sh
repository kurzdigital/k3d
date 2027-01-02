#!/bin/bash

CURR_DIR="$( cd "$( dirname "${BASH_SOURCE[0]}" )" >/dev/null 2>&1 && pwd )"
[ -d "$CURR_DIR" ] || { echo "FATAL: no current dir (maybe running in zsh?)";  exit 1; }

# shellcheck source=./common.sh
source "$CURR_DIR/common.sh"

### Step Setup ###
LOG_FILE="$TEST_OUTPUT_DIR/$( basename "${BASH_SOURCE[0]}" ).log"
exec >${LOG_FILE} 2>&1
export LOG_FILE

KUBECONFIG="$KUBECONFIG_ROOT/$( basename "${BASH_SOURCE[0]}" ).yaml"
export KUBECONFIG
### Step Setup ###

export CURRENT_STAGE="Test | node restart on create"

scripts="$(mktemp -d)"
trap 'rm -rf "$scripts"' EXIT

# The node runs every /bin/k3d-entrypoint-*.sh before k3s, and its filesystem survives a restart.

# Ends before k3s has written anything.
cat > "$scripts/before-k3s.sh" <<'EOF'
#!/bin/sh
[ -e /restarted ] && exit 0
touch /restarted
echo "this node fails once"
exit 1
EOF

# Ends while k3d writes /etc/hosts: k3d puts its new content into /tmp first. The next start fails
# too, so that the node is down for long enough.
cat > "$scripts/etc-hosts.sh" <<'EOF'
#!/bin/sh
[ -e /restarted-twice ] && exit 0
if [ -e /restarted ]; then touch /restarted-twice; exit 1; fi
(
  until ls /tmp/-etc-hosts-* >/dev/null 2>&1; do sleep 0.01; done
  touch /restarted
  kill -9 $PPID # /bin/k3d-entrypoint.sh
) >/dev/null 2>&1 &
EOF
chmod +x "$scripts"/*.sh

for case in before-k3s etc-hosts; do
  cluster="restart-$case"
  node="k3d-$cluster-agent-0"
  info "Creating cluster $cluster, agent-0 restarts ..."
  out="$($EXE cluster create "$cluster" --agents 2 --subnet auto --wait --timeout 180s \
    --volume "$scripts/$case.sh:/bin/k3d-entrypoint-zz-restart.sh@agent:0" 2>&1)" \
    || { echo "$out"; failed "could not create cluster $cluster"; }
  echo "$out"

  [ "$(docker inspect -f '{{.RestartCount}}' "$node")" -gt 0 ] || failed "$node did not restart"
  check_clusters "$cluster" || failed "cluster $cluster is not reachable"
  kubectl wait --for=condition=Ready node --all --timeout=90s || failed "not all nodes are ready"
  check_multi_node "$cluster" 3 || failed "expected 3 nodes in $cluster"
  docker exec "$node" grep -q host.k3d.internal /etc/hosts || failed "no host.k3d.internal in /etc/hosts of $node"
  if [ "$case" = before-k3s ]; then
    docker logs "$node" 2>&1 | grep -q "this node fails once" || failed "the log of $node does not say why it ended"
  else
    # Only here: Podman may keep the log stream open over a restart, then k3d does not notice the other one.
    grep -q "Failed to write /etc/hosts of node '$node'" <<<"$out" || failed "$node did not restart while k3d was writing /etc/hosts"
  fi
  $EXE cluster delete "$cluster" || failed "could not delete cluster $cluster"
done

exit 0
