backup=$config.nvidia-gpu.$(date -u +%Y%m%dT%H%M%SZ)
cp -p "$config" "$backup"
# containerd's default config imports the host's own containerd's drop-ins, which override this one's.
sed -i "s#/etc/containerd/conf.d#/etc/$runtime/conf.d#" "$config"
# The toolkit into the host's /usr/local/nvidia (mounted at the same path, so the runtime's
# configuration names host paths), nvidia the runtime's default; the host's own driver. A container
# gets the GPUs the device plugin gave it and no other: an image's NVIDIA_VISIBLE_DEVICES (all, in
# every CUDA image) is not taken from an unprivileged container, the plugin's list comes as mounts.
# The toolkit would start from what the host's own containerd dumps (docker's, not the kubelet's), which
# it finds no executable for here: it reads the file it writes.
ROOT=/usr/local/nvidia RUNTIME=containerd RUNTIME_CONFIG="$config" RUNTIME_RESTART_MODE=none NO_DAEMON=true \
  CONTAINERD_SET_AS_DEFAULT=true NVIDIA_DRIVER_ROOT=/ DRIVER_ROOT_CTR_PATH=/host TOOLKIT_PID_FILE=/run/nvidia/toolkit.pid \
  RUNTIME_EXECUTABLE_PATH=/nonexistent \
  ACCEPT_NVIDIA_VISIBLE_DEVICES_ENVVAR_WHEN_UNPRIVILEGED=false ACCEPT_NVIDIA_VISIBLE_DEVICES_AS_VOLUME_MOUNTS=true \
  /work/nvidia-toolkit
if cmp -s "$config" "$backup"; then
  rm "$backup"
  echo "$runtime already runs the NVIDIA runtime by default"
else
  # One that does not start on its changed config gets the one it had back.
  nsenter -t 1 -m -u -i -n -p -- systemctl restart "$runtime" ||
    { cp -p "$backup" "$config"; echo "cannot restart $runtime; its config is restored"; exit 1; }
  echo "$runtime restarted with the NVIDIA runtime by default; was ${backup#/host}"
fi
