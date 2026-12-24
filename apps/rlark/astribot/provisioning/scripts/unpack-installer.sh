# Takes the installer (stdin), which must be of sha256 $expect, unpacks it where the join's installer is and marks it with
# its sha256 (bundle.sha256, which the code's line reads too).
set -eu
received=/var/lib/rlark/installer.tar.new
install -d /var/lib/rlark
cat > "$received"
sum=$(sha256sum "$received" | cut -d' ' -f1)
echo "sha256=$sum"
[ "$sum" = "$expect" ] || { rm -f "$received"; echo "the installer received is not of sha256 $expect" >&2; exit 1; }
rm -rf "$bootstrap.new" && mkdir "$bootstrap.new" && tar -x -C "$bootstrap.new" -f "$received"
rm -rf "$bootstrap" && mv "$bootstrap.new" "$bootstrap" && rm "$received"
echo "$sum" > "$bootstrap/bundle.sha256"
