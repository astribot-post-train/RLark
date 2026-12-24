# Prints the serial the entry device's firmware file (FILE) holds, without the NUL that ends it.
tr -d '\000' < "$FILE"
