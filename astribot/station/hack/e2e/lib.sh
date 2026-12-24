# What the isolated runs share. Sourced; REPO is the repository's root.

# go_image IMAGE ROOT ENTRYPOINT USER DIRECTORY PACKAGE: the image of a Go program of the tree: PACKAGE of the
# module in DIRECTORY as ENTRYPOINT, beside whatever the directory ROOT holds already.
go_image() {
  local image=$1 root=$2 entrypoint=$3 user=$4 directory=$5 package=$6
  mkdir -p "$root$(dirname "$entrypoint")" "$root/tmp" && chmod 1777 "$root/tmp"
  (cd "$REPO/$directory" && GOWORK=off CGO_ENABLED=0 go build -trimpath -o "$root$entrypoint" "$package")
  printf 'FROM scratch\nCOPY . /\nUSER %s\nENTRYPOINT ["%s"]\n' "$user" "$entrypoint" > "$root.Dockerfile"
  docker build -q -f "$root.Dockerfile" -t "$image" "$root" >/dev/null
}

# server_certificate DIRECTORY CA NAME [ADDRESS]: ca.crt of a new CA named CA, and NAME.crt and NAME.key, which it
# issues for NAME (and ADDRESS).
server_certificate() {
  mkdir -p "$1"
  (cd "$1"
   openssl req -x509 -newkey rsa:2048 -nodes -days 30 -subj "/CN=$2" -keyout ca.key -out ca.crt 2>/dev/null
   openssl req -newkey rsa:2048 -nodes -subj "/CN=$3" -keyout "$3.key" -out "$3.csr" 2>/dev/null
   openssl x509 -req -in "$3.csr" -CA ca.crt -CAkey ca.key -CAcreateserial -days 30 -out "$3.crt" \
     -extfile <(echo "subjectAltName=DNS:$3${4:+,IP:$4}") 2>/dev/null
   chmod 644 ./*.key)
}
