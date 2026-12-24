# Prints the value of KEY in the YAML file FILE on the machine; nothing where the file or the key is missing.
sed -n "s/^$KEY: *//p" "$FILE" || true
