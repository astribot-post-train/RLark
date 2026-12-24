# RLark's login key in root's authorized_keys, a line that ends with its name.
authorized=/root/.ssh/authorized_keys

# authorize_login_key adds the key's line ($line), once.
authorize_login_key() {
  install -d -m 700 /root/.ssh && touch "$authorized" && chmod 600 "$authorized" &&
    { grep -qxF "$line" "$authorized" || echo "$line" >> "$authorized"; }
}

forget_login_key() {
  [ ! -e "$authorized" ] || sed -i --follow-symlinks '/ rlark-login$/d' "$authorized"
}
