# What the machine says of its installation, a "key=value" to the line (installObservation);
# with WITH_INSTALLER set, the digest of the installer it holds too.
B=/var/lib/rlark/bootstrap
echo "operation=$(cat $B/operation 2>/dev/null)"
echo "unit=$(systemctl is-active rlark-node-install 2>/dev/null)"
echo "result=$(cat $B/install.result 2>/dev/null)"
echo "certificate=$(sed -n '/BEGIN CERTIFICATE/,/END CERTIFICATE/p' /var/lib/kubelet/pki/kubelet-client-current.pem 2>/dev/null | base64 -w0)"
echo "failed=$({ grep -a 'FAILED\|refused\|required' $B/install.log || tail -n 3 $B/install.log; } 2>/dev/null | tail -3 | tr '\n' ' ' | cut -c1-300)"
[ -z "${WITH_INSTALLER:-}" ] || echo "installer=$(sha256sum $B/installer.tar 2>/dev/null | cut -d' ' -f1)"
