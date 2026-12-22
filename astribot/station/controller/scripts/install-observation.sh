# What the machine says of its installation, a "key=value" to the line (installObservation).
B=/var/lib/rlark/bootstrap
echo "operation=$(cat $B/operation 2>/dev/null)"
echo "unit=$(systemctl is-active rlark-node-install 2>/dev/null)"
echo "result=$(cat $B/install.result 2>/dev/null)"
echo "certificate=$(sed -n '/BEGIN CERTIFICATE/,/END CERTIFICATE/p' /var/lib/kubelet/pki/kubelet-client-current.pem 2>/dev/null | base64 -w0)"
echo "failed=$({ grep -a 'FAILED\|refused\|required' $B/install.log || tail -n 3 $B/install.log; } 2>/dev/null | tail -3 | tr '\n' ' ' | cut -c1-300)"
