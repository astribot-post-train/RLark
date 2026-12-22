# Takes the installer on stdin, checks its digest (DIGEST) and unpacks it, at
# the lowest priority: somebody may be using the machine meanwhile.
set -eu
renice -n 19 $$ >/dev/null
ionice -c 3 -p $$ || true
B=/var/lib/rlark/bootstrap
mkdir -p $B
cat > $B/installer.tar.new
echo "$DIGEST  $B/installer.tar.new" | sha256sum -c - >/dev/null
tar -xf $B/installer.tar.new -C $B
mv $B/installer.tar.new $B/installer.tar
