find /device-data -xdev ! \( -user 0 -group 0 \) -exec chown -h 0:0 {} +
find /device-data -xdev -type d ! -perm -u+rwx -exec chmod u+rwx {} +
find /device-data -xdev -type f ! -perm -u+rw -exec chmod u+rw {} +
chmod 0755 /device-data
